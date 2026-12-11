package terraform

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Azure/mapotf/pkg/backup"
	"github.com/Azure/mapotf/pkg/fs"
	"github.com/ahmetb/go-linq/v3"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/spf13/afero"
)

var wantedTypes = map[string]func(module *Module) *[]*RootBlock{
	"resource": func(m *Module) *[]*RootBlock {
		return &m.ResourceBlocks
	},
	"data": func(m *Module) *[]*RootBlock {
		return &m.DataBlocks
	},
	"ephemeral": func(m *Module) *[]*RootBlock {
		return &m.EphemeralBlocks
	},
	"module": func(m *Module) *[]*RootBlock {
		return &m.ModuleBlocks
	},
	"terraform": func(m *Module) *[]*RootBlock {
		return &m.TerraformBlocks
	},
	"variable": func(m *Module) *[]*RootBlock { return &m.Variables },
	"output":   func(m *Module) *[]*RootBlock { return &m.Outputs },
	"moved":    func(m *Module) *[]*RootBlock { return &m.MovedBlocks },
	"check":    func(m *Module) *[]*RootBlock { return &m.CheckBlocks },
}

type Module struct {
	Dir             string
	AbsDir          string
	writeFiles      map[string]*hclwrite.File
	lock            *sync.Mutex
	ResourceBlocks  []*RootBlock
	DataBlocks      []*RootBlock
	EphemeralBlocks []*RootBlock
	ModuleBlocks    []*RootBlock
	TerraformBlocks []*RootBlock
	Variables       []*RootBlock
	Outputs         []*RootBlock
	Locals          []*RootBlock
	MovedBlocks     []*RootBlock
	CheckBlocks     []*RootBlock
	Key             string
	Source          string
	Version         string
	GitHash         string
	TestFile        string
	TestBlocks      []*RootBlock
}

func (m *Module) loadConfig(cfg, filename string) error {
	writeFile, diag := hclwrite.ParseConfig([]byte(cfg), filename, hcl.InitialPos)
	if diag.HasErrors() {
		return diag
	}
	readFile, diag := hclsyntax.ParseConfig([]byte(cfg), filename, hcl.InitialPos)
	if diag.HasErrors() {
		return diag
	}
	m.writeFiles[filename] = writeFile
	readBlocks := readFile.Body.(*hclsyntax.Body).Blocks
	writeBlocks := writeFile.Body().Blocks()
	for i, rb := range readBlocks {
		if rb.Type == "locals" {
			m.loadLocals(rb, writeBlocks[i])
			continue
		}
		getter, want := wantedTypes[rb.Type]
		if !want {
			continue
		}
		hclBlock := NewBlock(m, rb, writeBlocks[i])
		if rb.Type == "check" {
			hclBlock.source = cfg
		}
		blocks := getter(m)
		*blocks = append(*blocks, hclBlock)
	}
	return nil
}

type ModuleRef struct {
	Key      string `json:"Key"`
	Source   string `json:"Source"`
	Dir      string `json:"Dir"`
	AbsDir   string
	Version  string `json:"Version"`
	GitHash  string
	TestFile string
}

func LoadModule(mr ModuleRef) (*Module, error) {
	if mr.TestFile != "" {
		return loadTestFile(mr)
	}
	files, err := afero.ReadDir(fs.Fs, mr.AbsDir)
	if err != nil {
		return nil, err
	}
	m := &Module{
		Dir:        mr.Dir,
		AbsDir:     mr.AbsDir,
		writeFiles: make(map[string]*hclwrite.File),
		lock:       &sync.Mutex{},
		Key:        mr.Key,
		Source:     mr.Source,
		Version:    mr.Version,
		GitHash:    mr.GitHash,
	}
	// Stable iteration order makes the synthetic addresses we assign below
	// (moved blocks) deterministic across runs.
	sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		if !strings.HasSuffix(f.Name(), ".tf") || f.Name() == "override.tf" || strings.HasSuffix(f.Name(), "_override.tf") {
			continue
		}
		n := filepath.Join(mr.AbsDir, f.Name())
		content, err := afero.ReadFile(fs.Fs, n)
		if err != nil {
			return nil, err
		}
		if err = m.loadConfig(string(content), f.Name()); err != nil {
			return nil, err
		}
	}
	// Moved blocks carry no native labels. Assign declaration-order synthetic
	// labels so they have unique addresses ("moved.0", "moved.1", ...) and can
	// be looked up via cfg.RootBlock(address).
	for i, b := range m.MovedBlocks {
		label := strconv.Itoa(i)
		b.Labels = []string{label}
		b.Address = "moved." + label
	}
	return m, nil
}

func (m *Module) SaveToDisk() error {
	m.lock.Lock()
	defer m.lock.Unlock()
	if m.TestFile != "" {
		if len(m.writeFiles) != 1 || m.writeFiles[m.TestFile] == nil {
			return fmt.Errorf("test-file mode can only write %q", m.TestFile)
		}
		if _, err := testFileSyntax(m.writeFiles[m.TestFile].Bytes(), m.TestFile); err != nil {
			return fmt.Errorf("invalid transformed test file: %w", err)
		}
	}
	for fn, wf := range m.writeFiles {
		if err := m.ValidateTargetFile(fn); err != nil {
			return err
		}
		absPath := filepath.Join(m.AbsDir, fn)
		if err := rejectSymlinkPath(m.AbsDir, fn); err != nil {
			return err
		}
		exist, err := afero.Exists(fs.Fs, absPath)
		if err != nil {
			return err
		}
		if !exist {
			absNewFilePath := absPath + backup.NewFileExtension
			if err := rejectSymlinkPath(m.AbsDir, fn+backup.NewFileExtension); err != nil {
				return err
			}
			err = afero.WriteFile(fs.Fs, absNewFilePath, []byte{}, 0644)
			if err != nil {
				return err
			}
		}
		content := wf.Bytes()
		err = afero.WriteFile(fs.Fs, absPath, normalizeFileWhitespace(hclwrite.Format(content)), 0644)
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) AddBlock(fileName string, block *hclwrite.Block) error {
	if err := m.ValidateTargetFile(fileName); err != nil {
		return err
	}
	if m.TestFile != "" {
		fileName = m.TestFile
	}
	func() {
		m.lock.Lock()
		defer m.lock.Unlock()
		if _, ok := m.writeFiles[fileName]; !ok {
			m.writeFiles[fileName] = hclwrite.NewFile()
		}
	}()
	writeFile := m.writeFiles[fileName]
	lock.Lock(fileName)
	defer lock.Unlock(fileName)
	tokens := writeFile.Body().BuildTokens(nil)
	if len(tokens) > 1 && tokens[len(tokens)-1].Type != hclsyntax.TokenNewline {
		writeFile.Body().AppendNewline()
	}
	// AppendBlock (rather than AppendUnstructuredTokens(block.BuildTokens(nil)))
	// inserts the block as a structured element, so subsequent body.Blocks()
	// walks — including the ones inside RemoveBlock — can find it. Any extra
	// trailing whitespace is canonicalized by normalizeFileWhitespace in
	// SaveToDisk.
	writeFile.Body().AppendBlock(block)
	return nil
}

func (m *Module) ValidateTargetFile(fileName string) error {
	if !filepath.IsLocal(fileName) {
		return fmt.Errorf("target filename %q must be local to the module", fileName)
	}
	if m.TestFile != "" {
		if filepath.Clean(fileName) != m.TestFile {
			return fmt.Errorf("test-file mode can only write %q, not %q", m.TestFile, fileName)
		}
		return nil
	}
	if filepath.Base(fileName) != fileName {
		return fmt.Errorf("target filename %q must be in the module root", fileName)
	}
	if !strings.HasSuffix(fileName, ".tf") {
		return fmt.Errorf("target filename %q must end with .tf", fileName)
	}
	return nil
}

func rejectSymlinkPath(root, relativePath string) error {
	root = filepath.Clean(root)
	path := filepath.Clean(filepath.Join(root, relativePath))
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("target path %q escapes the module directory", relativePath)
	}
	for current := path; current != root; current = filepath.Dir(current) {
		info, supported, err := fs.LstatIfPossible(current)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("cannot inspect target path %q: %w", current, err)
		}
		if err == nil && !supported {
			return fmt.Errorf("cannot verify target path %q is not a symlink", current)
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("target path %q must not be a symlink", current)
		}
		if filepath.Dir(current) == current {
			return fmt.Errorf("target path %q escapes the module directory", relativePath)
		}
	}
	return nil
}

func (m *Module) RemoveBlock(block *hclwrite.Block) {
	m.lock.Lock()
	defer m.lock.Unlock()

	for _, file := range m.writeFiles {
		body := file.Body()
		for _, b := range body.Blocks() {
			if b == block {
				body.RemoveBlock(b)
				return
			}
		}
	}

	// Test provider identities include aliases, so labels alone are not a safe fallback.
	if m.TestFile != "" {
		return
	}

	targetType := block.Type()
	targetLabels := block.Labels()

	for _, file := range m.writeFiles {
		body := file.Body()
		for _, b := range body.Blocks() {
			bType := b.Type()
			if bType == targetType && labelsEqual(b.Labels(), targetLabels) {
				body.RemoveBlock(b)
				return
			}
		}
	}
}

// Helper function to compare if two label slices are equal
func labelsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func (m *Module) loadLocals(rb *hclsyntax.Block, wb *hclwrite.Block) {
	for attrName, attr := range rb.Body.Attributes {
		rootBlock := NewBlock(m, &hclsyntax.Block{
			Type:   "local",
			Labels: []string{attrName},
			Body: &hclsyntax.Body{
				Attributes: map[string]*hclsyntax.Attribute{
					attrName: attr,
				},
				Blocks:   []*hclsyntax.Block{},
				SrcRange: rb.TypeRange,
				EndRange: rb.CloseBraceRange,
			},
			TypeRange:       rb.TypeRange,
			LabelRanges:     rb.LabelRanges,
			OpenBraceRange:  rb.OpenBraceRange,
			CloseBraceRange: rb.CloseBraceRange,
		}, wb)
		m.Locals = append(m.Locals, rootBlock)
	}
}

func (m *Module) Blocks() []*RootBlock {
	if m.TestFile != "" {
		return m.TestBlocks
	}
	var blocks []*RootBlock
	linq.From(m.TerraformBlocks).Concat(linq.From(m.Locals)).
		Concat(linq.From(m.Outputs)).Concat(linq.From(m.Variables)).
		Concat(linq.From(m.DataBlocks)).Concat(linq.From(m.EphemeralBlocks)).
		Concat(linq.From(m.ResourceBlocks)).
		Concat(linq.From(m.ModuleBlocks)).Concat(linq.From(m.MovedBlocks)).
		Concat(linq.From(m.CheckBlocks)).
		ToSlice(&blocks)
	return blocks
}
