package dice

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

const (
	deckAIUploadMaxBytes    = 64 << 20
	deckAIExtractedMaxBytes = 64 << 20
	deckAIEntryMaxBytes     = 32 << 20
	deckAIEntryMaxCount     = 500
	deckAIArchiveMaxDepth   = 8
	deckAICandidateMaxBytes = 8 << 20
	deckAIInfoYamlMaxBytes  = 4 << 10
)

var errDeckAINotText = errors.New("不是文本文件")

func newDeckAIJobID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("生成任务 ID 失败")
	}
	return hex.EncodeToString(b), nil
}

// Import 同步完成保存、解包、候选扫描和本地预检。
// 成功返回的 job 已经写入 jobs/<id>/meta.json；失败时整个临时目录会被删除。
func (m *DeckAIManager) Import(r io.Reader, filename string, declaredSize int64) (*DeckAIJob, error) {
	limits := m.Snapshot().Limits
	maxUploadBytes := limits.MaxUploadMB << 20
	if maxUploadBytes <= 0 {
		maxUploadBytes = deckAIUploadMaxBytes
	}
	maxExtractedBytes := limits.MaxExtractedMB << 20
	if maxExtractedBytes <= 0 {
		maxExtractedBytes = deckAIExtractedMaxBytes
	}
	maxSourceBytes := limits.MaxSourceKB << 10
	if maxSourceBytes <= 0 {
		maxSourceBytes = deckAICandidateMaxBytes
	}
	if declaredSize > maxUploadBytes {
		return nil, fmt.Errorf("文件超过 %dMB", maxUploadBytes>>20)
	}
	jobID, err := newDeckAIJobID()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.jobsDir, 0o700); err != nil {
		return nil, errors.New("创建任务目录失败: " + err.Error())
	}
	tmpDir := filepath.Join(m.jobsDir, ".tmp-"+jobID)
	finalDir := filepath.Join(m.jobsDir, jobID)
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return nil, errors.New("创建任务目录失败: " + err.Error())
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	sourcePath := filepath.Join(tmpDir, "source.raw")
	sourceSize, err := writeDeckAISource(sourcePath, r, maxUploadBytes)
	if err != nil {
		return nil, err
	}
	isZip, err := isDeckAIZipFile(sourcePath)
	if err != nil {
		return nil, err
	}

	var warnings []string
	if isZip {
		zipWarnings, err := extractDeckAIZip(sourcePath, filepath.Join(tmpDir, "bundle"), maxExtractedBytes)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, zipWarnings...)
	}

	candidates, candidateWarnings, err := scanDeckAICandidates(tmpDir, isZip, filename, maxSourceBytes)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, candidateWarnings...)
	if len(candidates) == 0 {
		return nil, errors.New("没有找到可解析的文本文件")
	}
	if isZip && deckAIHasOfficeContentTypes(tmpDir) && !deckAIHasNonXMLCandidate(candidates) {
		return nil, errors.New("疑似 xlsx/docx 文件，暂不支持")
	}
	var selected *DeckAICandidate
	for _, c := range candidates {
		if !c.TooLarge {
			selected = c
			break
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("候选文件都超过 %dKB，无法预检", maxSourceBytes>>10)
	}

	precheck, text, err := runDeckAIPrecheck(tmpDir, selected)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, precheck.Warnings...)
	if err := os.WriteFile(filepath.Join(tmpDir, "source.txt"), text, 0o600); err != nil {
		return nil, errors.New("保存源文本失败: " + err.Error())
	}

	now := time.Now()
	meta := &DeckAIJobMeta{
		ID:             jobID,
		CreatedAt:      now,
		UpdatedAt:      now,
		SourceName:     sanitizeDeckAISourceName(filename),
		SourceSize:     sourceSize,
		IsZip:          isZip,
		Encoding:       precheck.Encoding,
		Converted:      precheck.Converted,
		CandidateIndex: selected.Index,
		Candidates:     candidates,
		Precheck:       precheck,
		Warnings:       warnings,
		Groups:         precheck.Groups,
		Items:          precheck.Items,
	}
	if infoYaml := readDeckAIInfoYaml(tmpDir, selected); infoYaml != "" {
		meta.Extra = map[string]any{"infoYaml": infoYaml}
	}
	if precheck.Ready {
		meta.Status = DeckAIJobStatusReady
		meta.ResultName = precheck.ResultName
		meta.ResultExt = precheck.ResultExt
		meta.ResultSize = int64(len(text))
		if err := os.WriteFile(filepath.Join(tmpDir, "result.payload"), text, 0o600); err != nil {
			return nil, errors.New("保存预检结果失败: " + err.Error())
		}
	} else {
		meta.Status = DeckAIJobStatusNeedAI
	}
	if err := writeDeckAIJobMeta(tmpDir, meta); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return nil, errors.New("保存任务失败: " + err.Error())
	}
	success = true

	job := &DeckAIJob{ID: jobID, Dir: finalDir, Meta: meta}
	m.jobsMu.Lock()
	m.jobs[jobID] = job
	m.jobsMu.Unlock()
	return job, nil
}

func writeDeckAISource(dst string, r io.Reader, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		maxBytes = deckAIUploadMaxBytes
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, errors.New("保存上传文件失败: " + err.Error())
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, errors.New("读取上传文件失败: " + copyErr.Error())
	}
	if closeErr != nil {
		return 0, errors.New("保存上传文件失败: " + closeErr.Error())
	}
	if n > maxBytes {
		return 0, fmt.Errorf("文件超过 %dMB", maxBytes>>20)
	}
	return n, nil
}

// readDeckAIInfoYaml 读取候选同目录或压缩包根目录的 info.yaml，供 AI 提示词
// 保留标题、作者、版本等元数据。读取失败或为空时返回空字符串。
func readDeckAIInfoYaml(jobTmpDir string, candidate *DeckAICandidate) string {
	if candidate == nil || !strings.HasPrefix(candidate.Path, "bundle/") {
		return ""
	}
	bundleDir := filepath.Join(jobTmpDir, "bundle")
	candidatePath := filepath.Join(jobTmpDir, filepath.FromSlash(candidate.Path))
	dirs := []string{filepath.Dir(candidatePath), bundleDir}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "info.yaml"))
		if err != nil {
			continue
		}
		text := deckATruncateBytes(string(data), deckAIInfoYamlMaxBytes)
		if strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func isDeckAIZipFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, errors.New("读取上传文件失败: " + err.Error())
	}
	defer func() { _ = f.Close() }()
	header := make([]byte, 4)
	n, err := io.ReadFull(f, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false, errors.New("读取上传文件失败: " + err.Error())
	}
	header = header[:n]
	if bytes.HasPrefix(header, []byte{'P', 'K', 0x03, 0x04}) {
		return true, nil
	}
	if bytes.HasPrefix(header, []byte{'P', 'K', 0x05, 0x06}) {
		return true, nil
	}
	return false, nil
}

func extractDeckAIZip(zipPath, destDir string, maxExtractedBytes int64) ([]string, error) {
	if maxExtractedBytes <= 0 {
		maxExtractedBytes = deckAIExtractedMaxBytes
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, errors.New("压缩包无法读取")
	}
	defer func() { _ = zr.Close() }()
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, errors.New("创建解包目录失败: " + err.Error())
	}

	seen := map[string]bool{}
	var total int64
	validEntries := 0
	var warnings []string
	for _, f := range zr.File {
		name, err := decodeDeckAIZipName(f)
		if err != nil {
			return nil, err
		}
		clean, err := validateDeckAIArchivePath(name)
		if err != nil {
			return nil, err
		}
		if shouldSkipDeckAIArchiveEntry(clean) {
			continue
		}
		if f.Flags&0x1 != 0 {
			return nil, fmt.Errorf("压缩包包含加密条目: %s", clean)
		}
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("压缩包包含符号链接: %s", clean)
		}
		if seen[clean] {
			return nil, fmt.Errorf("压缩包包含重复路径: %s", clean)
		}
		seen[clean] = true
		validEntries++
		if validEntries > deckAIEntryMaxCount {
			return nil, fmt.Errorf("压缩包条目超过 %d 个", deckAIEntryMaxCount)
		}
		if strings.Count(clean, "/") > deckAIArchiveMaxDepth {
			return nil, fmt.Errorf("压缩包目录层级过深: %s", clean)
		}
		if f.UncompressedSize64 > uint64(deckAIEntryMaxBytes) {
			return nil, fmt.Errorf("压缩包内文件超过 8MB: %s", clean)
		}

		target := filepath.Join(destDir, filepath.FromSlash(clean))
		if !isDeckAIPathInside(destDir, target) {
			return nil, fmt.Errorf("压缩包路径越界: %s", clean)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, errors.New("创建解包目录失败: " + err.Error())
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, errors.New("创建解包目录失败: " + err.Error())
		}
		written, err := extractDeckAIZipEntry(f, target)
		if err != nil {
			return nil, err
		}
		total += written
		if total > maxExtractedBytes {
			return nil, fmt.Errorf("解压后超过 %dMB", maxExtractedBytes>>20)
		}
	}
	if validEntries == 0 {
		warnings = append(warnings, "压缩包没有可用的文件")
	}
	return warnings, nil
}

func extractDeckAIZipEntry(f *zip.File, target string) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("读取压缩包条目失败: %s", f.Name)
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, errors.New("写入解包文件失败: " + err.Error())
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, deckAIEntryMaxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, errors.New("解包文件失败: " + copyErr.Error())
	}
	if closeErr != nil {
		return 0, errors.New("解包文件失败: " + closeErr.Error())
	}
	if n > deckAIEntryMaxBytes {
		return 0, fmt.Errorf("压缩包内文件超过 8MB: %s", f.Name)
	}
	return n, nil
}

func decodeDeckAIZipName(f *zip.File) (string, error) {
	name := f.Name
	if f.NonUTF8 || !utf8.ValidString(name) {
		decoded, err := simplifiedchinese.GB18030.NewDecoder().String(name)
		if err != nil {
			return "", fmt.Errorf("压缩包文件名编码无法识别: %s", name)
		}
		return decoded, nil
	}
	return name, nil
}

func validateDeckAIArchivePath(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.ContainsRune(name, 0) {
		return "", errors.New("压缩包包含非法路径")
	}
	if strings.HasPrefix(name, "/") || path.IsAbs(name) {
		return "", fmt.Errorf("压缩包包含绝对路径: %s", name)
	}
	if len(name) >= 2 && name[1] == ':' {
		return "", fmt.Errorf("压缩包包含盘符路径: %s", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("压缩包包含越界路径: %s", name)
	}
	return clean, nil
}

func isDeckAIPathInside(root, target string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func shouldSkipDeckAIArchiveEntry(name string) bool {
	clean := strings.TrimSuffix(name, "/")
	if clean == "" {
		return true
	}
	for _, part := range strings.Split(clean, "/") {
		if part == "__MACOSX" {
			return true
		}
	}
	base := path.Base(clean)
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}

func scanDeckAICandidates(jobTmpDir string, isZip bool, sourceName string, maxCandidateBytes int64) ([]*DeckAICandidate, []string, error) {
	if maxCandidateBytes <= 0 {
		maxCandidateBytes = deckAICandidateMaxBytes
	}
	type candidateFile struct {
		rel  string
		name string
		size int64
	}
	var files []candidateFile
	if isZip {
		bundleDir := filepath.Join(jobTmpDir, "bundle")
		err := filepath.WalkDir(bundleDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(bundleDir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel != "." && shouldSkipDeckAICandidateDir(rel) {
					return fs.SkipDir
				}
				return nil
			}
			if shouldSkipDeckAICandidate(rel) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			files = append(files, candidateFile{rel: rel, name: path.Base(rel), size: info.Size()})
			return nil
		})
		if err != nil {
			return nil, nil, errors.New("扫描解包目录失败: " + err.Error())
		}
	} else {
		info, err := os.Stat(filepath.Join(jobTmpDir, "source.raw"))
		if err != nil {
			return nil, nil, errors.New("读取上传文件失败: " + err.Error())
		}
		files = append(files, candidateFile{rel: "source.raw", name: sourceName, size: info.Size()})
	}

	var candidates []*DeckAICandidate
	var warnings []string
	for _, f := range files {
		ext := strings.ToLower(path.Ext(f.name))
		score := deckAICandidateScore(ext)
		storedPath := deckAICandidateStoredPath(isZip, f.rel)
		if f.size > maxCandidateBytes {
			msg := fmt.Sprintf("%s 超过 %dKB，不参与自动选择", f.name, maxCandidateBytes>>10)
			warnings = append(warnings, msg)
			candidates = append(candidates, &DeckAICandidate{
				Path: storedPath, Name: f.name, Size: f.size, Ext: ext,
				Score: score, TooLarge: true, Warning: fmt.Sprintf("超过 %dKB", maxCandidateBytes>>10),
			})
			continue
		}
		data, err := os.ReadFile(filepath.Join(jobTmpDir, filepath.FromSlash(storedPath)))
		if err != nil {
			continue
		}
		if _, _, _, err := decodeDeckAIText(data); err != nil {
			continue
		}
		candidates = append(candidates, &DeckAICandidate{
			Path: storedPath, Name: f.name, Size: f.size, Ext: ext, Score: score,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		if candidates[i].Size != candidates[j].Size {
			return candidates[i].Size > candidates[j].Size
		}
		return candidates[i].Name < candidates[j].Name
	})
	for i, c := range candidates {
		c.Index = i
	}
	return candidates, warnings, nil
}

func shouldSkipDeckAICandidateDir(rel string) bool {
	lower := strings.ToLower(rel)
	return lower == "assets/images" || strings.HasSuffix(lower, "/assets/images")
}

func deckAICandidateStoredPath(isZip bool, rel string) string {
	if isZip {
		return "bundle/" + rel
	}
	return rel
}

func deckAIHasOfficeContentTypes(jobTmpDir string) bool {
	_, err := os.Stat(filepath.Join(jobTmpDir, "bundle", "[Content_Types].xml"))
	return err == nil
}

func deckAIHasNonXMLCandidate(candidates []*DeckAICandidate) bool {
	for _, c := range candidates {
		if !strings.EqualFold(path.Ext(c.Name), ".xml") {
			return true
		}
	}
	return false
}

func shouldSkipDeckAICandidate(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	if base == "info.yaml" {
		return true
	}
	for _, prefix := range []string{"readme", "license", "changelog"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	if strings.Contains("/"+lower+"/", "/assets/images/") {
		return true
	}
	return strings.HasSuffix(base, ".deck")
}

func deckAICandidateScore(ext string) int {
	switch ext {
	case ".json", ".jsonc", ".hjson":
		return 50
	case ".yaml", ".yml":
		return 40
	case ".toml":
		return 30
	case ".txt", ".csv":
		return 20
	case "":
		return 10
	default:
		return 5
	}
}

// decodeDeckAIText 统一转成 UTF-8。含 NUL 或控制字符比例过高视为二进制。
func decodeDeckAIText(data []byte) (text []byte, encoding string, converted bool, err error) {
	if len(data) == 0 {
		return data, "UTF-8", false, nil
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		body := data[3:]
		if !utf8.Valid(body) || deckAIControlRatio(body) > 0.05 {
			return nil, "", false, errDeckAINotText
		}
		return body, "UTF-8 (BOM)", true, nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		decoded, err := textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM).NewDecoder().Bytes(data[2:])
		if err != nil || deckAIControlRatio(decoded) > 0.05 {
			return nil, "", false, errDeckAINotText
		}
		return decoded, "UTF-16 LE", true, nil
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		decoded, err := textunicode.UTF16(textunicode.BigEndian, textunicode.IgnoreBOM).NewDecoder().Bytes(data[2:])
		if err != nil || deckAIControlRatio(decoded) > 0.05 {
			return nil, "", false, errDeckAINotText
		}
		return decoded, "UTF-16 BE", true, nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, "", false, errDeckAINotText
	}
	if utf8.Valid(data) {
		if deckAIControlRatio(data) > 0.05 {
			return nil, "", false, errDeckAINotText
		}
		return data, "UTF-8", false, nil
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data)
	if err != nil || deckAIControlRatio(decoded) > 0.05 {
		return nil, "", false, errDeckAINotText
	}
	return decoded, "GB18030", true, nil
}

func deckAIControlRatio(data []byte) float64 {
	total := 0
	bad := 0
	for _, r := range string(data) {
		total++
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7F {
			bad++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(bad) / float64(total)
}

func sanitizeDeckAISourceName(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "deck"
	}
	runes := []rune(name)
	if len(runes) > 200 {
		name = string(runes[:200])
	}
	return name
}

func writeDeckAIJobMeta(dir string, meta *DeckAIJobMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return errors.New("序列化任务信息失败")
	}
	path := filepath.Join(dir, "meta.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return errors.New("保存任务信息失败: " + err.Error())
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return errors.New("保存任务信息失败: " + err.Error())
	}
	return nil
}
