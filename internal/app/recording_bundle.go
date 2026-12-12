package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type removalFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	info  os.FileInfo
}
type removalPlan struct {
	Root  string        `json:"root"`
	Files []removalFile `json:"files"`
	Bytes int64         `json:"bytes"`
	Token string        `json:"token"`
}

var staleRemoval = errors.New("Список файлов изменился. Откройте удаление заново")
var numberedMedia = regexp.MustCompile(`(?i)^(часть +|source +|part[-_ ]?)[0-9]+(\.audio)?\.(ts|mp4|mov|aac|m4a)(\.part)?$`)

func generatedStem(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) == ".recovery" {
		dir = filepath.Dir(dir)
	}
	if strings.HasSuffix(dir, " - sources") {
		return strings.TrimSuffix(dir, " - sources")
	}
	if strings.HasSuffix(dir, " - parts") {
		return strings.TrimSuffix(dir, " - parts")
	}
	if filepath.Base(filepath.Dir(dir)) == ".jeyvo" {
		return strings.TrimSuffix(filepath.Join(filepath.Dir(filepath.Dir(dir)), filepath.Base(dir)), ".audio")
	}
	return ""
}

func bundleStems(r Record) map[string]bool {
	stems := map[string]bool{}
	if r.OutputStem != "" {
		stems[filepath.Clean(r.OutputStem)] = true
	}
	for _, part := range r.Files {
		if stem := generatedStem(part.Path); stem != "" {
			stems[stem] = true
		} else if r.OutputStem == "" && filepath.IsAbs(part.Path) {
			stems[inferStemFromPart(part.Path)] = true
		}
	}
	for _, p := range r.SourceFiles {
		if stem := generatedStem(p.Path); stem != "" {
			stems[stem] = true
		}
	}
	return stems
}

// Only adopt the recorder's exact filenames. A day folder can contain many
// unrelated recordings, including titles with a common prefix.
func generatedParts(root, stem string) ([]string, error) {
	if _, ok := storageRel(root, stem); !ok || !filepath.IsAbs(stem) {
		return nil, errors.New("Путь записи вне хранилища")
	}
	var paths []string
	for _, dir := range []string{stem + " - parts", stem + " - sources", workDirFor(stem), workDirFor(stem + ".audio")} {
		for _, sub := range []string{"", ".recovery"} {
			folder := filepath.Join(dir, sub)
			entries, err := readBundleDir(root, folder)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				name := e.Name()
				if sub != "" {
					if !strings.HasSuffix(name, ".json") {
						continue
					}
					name = strings.TrimSuffix(name, ".json")
				}
				if numberedMedia.MatchString(name) {
					paths = append(paths, filepath.Join(folder, e.Name()))
				}
			}
		}
	}
	return paths, nil
}
func readBundleDir(root, dir string) ([]os.DirEntry, error) {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil, nil
	}
	if !safeStorageParents(root, filepath.Join(dir, "entry")) {
		return nil, errors.New("Небезопасная папка частей записи")
	}
	return os.ReadDir(dir)
}

func generatedFiles(root, stem string) ([]string, error) {
	paths, err := generatedParts(root, stem)
	if err != nil {
		return nil, err
	}
	entries, err := readBundleDir(root, filepath.Dir(stem))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if rejectedOutputName.MatchString(name) && rejectedOutputName.ReplaceAllString(name, "") == filepath.Base(stem) {
			paths = append(paths, filepath.Join(filepath.Dir(stem), name))
		}
	}
	for _, suffix := range []string{".mp4.joining.part", ".mov.joining.part", ".mp4.remux.part", ".mp4.building.mp4", ".partial.mp4", ".joining.mp4", ".joining.mov", ".chat.jsonl"} {
		paths = append(paths, stem+suffix)
	}
	paths = append(paths, recordSidecars(Record{OutputStem: stem, ChatFile: stem + ".chat.jsonl"})...)
	return paths, nil
}

// Interrupted recovery may have produced copies before their paths
// were committed to history. Their parent is keyed by the exact record ID.
var recoveryCopy = regexp.MustCompile("^source-[0-9]{3}\\.ts$")

func recoveredCopies(root, id string) ([]string, error) {
	if !validSearchID(id) {
		return nil, nil
	}
	dir := filepath.Join(root, "Jeyvo recovered - "+id)
	entries, err := readBundleDir(root, dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if recoveryCopy.MatchString(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
}

func validateRemovalPath(path, root string) (string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".mov", ".ts", ".m4a", ".aac", ".mkv", ".webm", ".json", ".jsonl", ".part", ".partial":
	default:
		return "", errors.New("неподдерживаемое расширение")
	}
	return validateRegularPath(path, root)
}

func makeRemovalPlan(root, key string, paths []string) (removalPlan, error) {
	plan := removalPlan{Root: root, Files: []removalFile{}}
	if !filepath.IsAbs(root) || !safeStorageParents(root, filepath.Join(root, "entry")) {
		return plan, errors.New("Папка записей недоступна или является ссылкой")
	}
	sort.Strings(paths)
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%s\x00", root, key)
	for i, path := range paths {
		if i > 0 && path == paths[i-1] {
			continue
		}
		abs, err := validateRemovalPath(path, root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return plan, err
		}
		rel, ok := storageRel(root, abs)
		if !ok || strings.HasPrefix(rel, ".jeyvo-trash"+string(os.PathSeparator)) || strings.HasPrefix(rel, ".jeyvo-deleting"+string(os.PathSeparator)) {
			return plan, errors.New("Недопустимый путь записи")
		}
		info, err := os.Lstat(abs)
		if err != nil {
			return plan, err
		}
		plan.Files = append(plan.Files, removalFile{rel, info.Size(), info})
		plan.Bytes += info.Size()
		fmt.Fprintf(hash, "%s\x00%d/%d\n", rel, info.Size(), info.ModTime().UnixNano())
	}
	plan.Token = fmt.Sprintf("%x", hash.Sum(nil))
	return plan, nil
}

func (p removalPlan) paths() ([]string, error) {
	var files []string
	for _, item := range p.Files {
		path := filepath.Join(p.Root, item.Path)
		fi, err := os.Lstat(path)
		if err != nil || !os.SameFile(fi, item.info) || fi.Size() != item.Bytes || !fi.ModTime().Equal(item.info.ModTime()) || !safeStorageParents(p.Root, path) {
			return nil, staleRemoval
		}
		files = append(files, path)
	}
	return files, nil
}

func protectOtherRecordings(state DiskState, id string, stems map[string]bool, paths []string) error {
	protected := map[string]bool{}
	for stem := range stems {
		protected[strings.ToLower(filepath.Clean(stem))] = true
	}
	for _, p := range paths {
		protected[strings.ToLower(filepath.Clean(p))] = true
	}
	for _, r := range state.Recordings {
		if r.ID == id {
			continue
		}
		collision := errors.New("Файлы используются другой записью. Удаление остановлено")
		for stem := range bundleStems(r) {
			if protected[strings.ToLower(stem)] {
				return collision
			}
		}
		for _, parts := range [][]Part{r.Files, r.SourceFiles} {
			for _, p := range parts {
				if protected[strings.ToLower(filepath.Clean(p.Path))] {
					return collision
				}
			}
		}
		if protected[strings.ToLower(r.ChatFile)] {
			return collision
		}
	}
	return nil
}

func (a *API) recordRemoval(state DiskState, r Record) (removalPlan, error) {
	var empty removalPlan
	if err := a.mayRemoveRecord(r); err != nil {
		return empty, err
	}
	root := rootForRecord(r, state.Settings)
	if root == "" {
		return empty, errors.New("Не задана папка записей")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return empty, err
	}
	stems := bundleStems(r)
	paths, err := recoveredCopies(root, r.ID)
	if err != nil {
		return empty, err
	}
	for _, parts := range [][]Part{r.Files, r.SourceFiles} {
		for _, part := range parts {
			paths = append(paths, filepath.Clean(part.Path))
			if strings.HasPrefix(filepath.Base(part.Path), ".jeyvo-vod-") {
				paths = append(paths, part.Path+".partial", part.Path+".partial.checkpoint.json")
			}
		}
	}
	for stem := range stems {
		generated, err := generatedFiles(root, stem)
		if err != nil {
			return empty, err
		}
		paths = append(paths, generated...)
	}
	if err := protectOtherRecordings(state, r.ID, stems, paths); err != nil {
		return empty, err
	}
	plan, err := makeRemovalPlan(root, r.ID, paths)
	if err != nil {
		return empty, err
	}
	if len(r.Files) == 1 && safeStorageParents(root, r.Files[0].Path) {
		variants, err := trackedRenditionFiles(r, root)
		if err != nil {
			return empty, err
		}
		if len(variants) > 0 {
			if err := protectOtherRecordings(state, r.ID, nil, variants); err != nil {
				return empty, err
			}
			return makeRemovalPlan(root, r.ID, append(paths, variants...))
		}
	}
	return plan, nil
}

// os.Remove only removes empty directories. Never remove the channel/day
// directory or an unrelated file that appeared after confirmation.
func cleanupBundleDirs(root string, moves []deletionMove) {
	dirs := map[string]bool{}
	for _, m := range moves {
		dir := filepath.Dir(m.From)
		if generatedStem(m.From) == "" && !strings.Contains(filepath.Base(dir), ".h265-") && !(strings.HasPrefix(filepath.Base(dir), "Jeyvo recovered - ") && recoveryCopy.MatchString(filepath.Base(m.From))) {
			continue
		}
		if filepath.Base(dir) == ".recovery" {
			dirs[dir] = true
			dir = filepath.Dir(dir)
		}
		dirs[dir] = true
		if filepath.Base(filepath.Dir(dir)) == ".jeyvo" {
			dirs[filepath.Dir(dir)] = true
		}
	}
	var ordered []string
	for dir := range dirs {
		ordered = append(ordered, dir)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ordered)))
	for _, dir := range ordered {
		if dir != root && safeStorageParents(root, filepath.Join(dir, "entry")) {
			_ = os.Remove(dir)
		}
	}
}
