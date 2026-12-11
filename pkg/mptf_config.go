package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Azure/mapotf/internal/hclengine"
	filesystem "github.com/Azure/mapotf/pkg/fs"
	"github.com/Azure/mapotf/pkg/terraform"
	"github.com/hashicorp/go-multierror"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/spf13/afero"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

var _ hclengine.Config = &MetaProgrammingTFConfig{}

type MetaProgrammingTFConfig struct {
	*hclengine.BaseConfig
	resourceBlocks  map[string]*terraform.RootBlock
	dataBlocks      map[string]*terraform.RootBlock
	ephemeralBlocks map[string]*terraform.RootBlock
	variableBlocks  map[string]*terraform.RootBlock
	localBlocks     map[string]*terraform.RootBlock
	outputBlocks    map[string]*terraform.RootBlock
	moduleBlocks    map[string]*terraform.RootBlock
	movedBlocks     map[string]*terraform.RootBlock
	checkBlocks     map[string]*terraform.RootBlock
	testBlocks      map[string]*terraform.RootBlock
	terraformBlock  *terraform.RootBlock
	allRootBlocks   []*terraform.RootBlock
	module          *terraform.Module

	providerSchemaRetrieverOnce sync.Once
	providerSchemaRetriever     TerraformProviderSchemaRetriever
}

func NewMetaProgrammingTFConfig(m *TerraformModuleRef, varConfigDir *string, hclBlocks []*hclengine.HclBlock, cliFlagAssignedVars []hclengine.CliFlagAssignedVariables, ctx context.Context) (*MetaProgrammingTFConfig, error) {
	baseConfig := hclengine.NewBasicConfigFromArgs(hclengine.NewBaseConfigArgs{
		Basedir:                  m.AbsDir,
		DslFullName:              "mapotf",
		DslAbbreviation:          "mptf",
		VarConfigDir:             varConfigDir,
		CliFlagAssignedVariables: cliFlagAssignedVars,
		Ctx:                      ctx,
		IgnoreUnknownVariables:   true,
	})
	baseConfig.OverrideFunctions = map[string]function.Function{
		"tohcl":          ToHclFunc,
		"object_entries": ObjectEntriesFunc,
	}
	cfg := &MetaProgrammingTFConfig{
		BaseConfig: baseConfig,
	}
	if err := cfg.reloadTerraformModule(m); err != nil {
		return nil, err
	}
	return cfg, hclengine.InitConfig(cfg, hclBlocks)
}

func (c *MetaProgrammingTFConfig) reloadTerraformModule(m *TerraformModuleRef) error {
	module, err := terraform.LoadModule(m.toTerraformPkgType())
	if err != nil {
		return err
	}
	c.resourceBlocks = groupByAddress(module.ResourceBlocks)
	c.dataBlocks = groupByAddress(module.DataBlocks)
	c.ephemeralBlocks = groupByAddress(module.EphemeralBlocks)
	c.moduleBlocks = groupByAddress(module.ModuleBlocks)
	c.variableBlocks = groupByAddress(module.Variables)
	c.outputBlocks = groupByAddress(module.Outputs)
	c.localBlocks = groupByAddress(module.Locals)
	c.movedBlocks = groupByAddress(module.MovedBlocks)
	c.checkBlocks = groupByAddress(module.CheckBlocks)
	c.testBlocks = groupByAddress(module.TestBlocks)
	if len(module.TerraformBlocks) > 0 {
		c.terraformBlock = module.TerraformBlocks[0]
	}
	c.allRootBlocks = module.Blocks()
	c.module = module
	return nil
}

func (c *MetaProgrammingTFConfig) Init(hclBlocks []*hclengine.HclBlock) error {
	return hclengine.InitConfig(c, hclBlocks)
}

func (c *MetaProgrammingTFConfig) RunPlan() error {
	if err := c.prefetchProviderSchemas(); err != nil {
		return err
	}
	return c.BaseConfig.RunPlan()
}

func (c *MetaProgrammingTFConfig) prefetchProviderSchemas() error {
	blocks := hclengine.Blocks[*ProviderSchemaData](c)
	sort.Slice(blocks, func(i, j int) bool {
		return blocks[i].Address() < blocks[j].Address()
	})

	requests := make([]providerSchemaRequest, 0, len(blocks))
	for _, block := range blocks {
		request, ok := providerSchemaRequestForPrefetch(block)
		if ok {
			requests = append(requests, request)
		}
	}
	if len(requests) == 0 {
		return nil
	}

	retriever, ok := c.getProviderSchemaRetriever().(providerSchemaPrefetcher)
	if !ok {
		return nil
	}
	return retriever.prefetch(requests)
}

func providerSchemaRequestForPrefetch(block *ProviderSchemaData) (providerSchemaRequest, bool) {
	if block == nil || block.BaseBlock == nil {
		return providerSchemaRequest{}, false
	}
	body := block.HclBlock().Body
	if _, ok := body.Attributes["for_each"]; ok {
		return providerSchemaRequest{}, false
	}
	if _, ok := body.Attributes["depends_on"]; ok {
		return providerSchemaRequest{}, false
	}

	evalContext := block.EvalContext()
	failedChecks, err := block.PreConditionCheck(evalContext)
	if err != nil || len(failedChecks) != 0 {
		return providerSchemaRequest{}, false
	}
	source, ok := knownStringAttribute(body.Attributes["provider_source"], evalContext)
	if !ok {
		return providerSchemaRequest{}, false
	}
	version, ok := knownStringAttribute(body.Attributes["provider_version"], evalContext)
	if !ok {
		return providerSchemaRequest{}, false
	}
	return providerSchemaRequest{
		providerSource:    source,
		versionConstraint: version,
	}, true
}

func knownStringAttribute(attribute *hclsyntax.Attribute, evalContext *hcl.EvalContext) (string, bool) {
	if attribute == nil {
		return "", false
	}
	value, diagnostics := attribute.Expr.Value(evalContext)
	if diagnostics.HasErrors() || !value.IsKnown() || value.IsNull() || value.Type() != cty.String {
		return "", false
	}
	return value.AsString(), true
}

func (c *MetaProgrammingTFConfig) getProviderSchemaRetriever() TerraformProviderSchemaRetriever {
	c.providerSchemaRetrieverOnce.Do(func() {
		c.providerSchemaRetriever = SchemaRetrieverFactory(c.Context())
		if retriever, ok := c.providerSchemaRetriever.(TerraformCliProviderSchemaRetriever); ok {
			retriever.workingDir = c.module.AbsDir
			c.providerSchemaRetriever = retriever
		}
	})
	return c.providerSchemaRetriever
}

func (c *MetaProgrammingTFConfig) ResourceBlocks() []*terraform.RootBlock {
	return c.slice(c.resourceBlocks)
}

func (c *MetaProgrammingTFConfig) DataBlocks() []*terraform.RootBlock {
	return c.slice(c.dataBlocks)
}

func (c *MetaProgrammingTFConfig) EphemeralBlocks() []*terraform.RootBlock {
	return c.slice(c.ephemeralBlocks)
}

func (c *MetaProgrammingTFConfig) VariableBlocks() []*terraform.RootBlock {
	return c.slice(c.variableBlocks)
}

func (c *MetaProgrammingTFConfig) OutputBlocks() []*terraform.RootBlock {
	return c.slice(c.outputBlocks)
}

func (c *MetaProgrammingTFConfig) LocalBlocks() []*terraform.RootBlock {
	return c.slice(c.localBlocks)
}

func (c *MetaProgrammingTFConfig) ModuleBlocks() []*terraform.RootBlock {
	return c.slice(c.moduleBlocks)
}

func (c *MetaProgrammingTFConfig) MovedBlocks() []*terraform.RootBlock {
	return c.slice(c.movedBlocks)
}

func (c *MetaProgrammingTFConfig) CheckBlocks() []*terraform.RootBlock {
	return c.slice(c.checkBlocks)
}

func (c *MetaProgrammingTFConfig) TerraformBlock() *terraform.RootBlock {
	return c.terraformBlock
}

// ModuleDir returns the absolute directory of the Terraform module mapotf is
// currently transforming. Used by data blocks that need to resolve paths
// declared in the caller's `.mptf.hcl` (for example `data "module_source"`
// auto-defaults its `base_dir` to this so relative sources resolve against
// the caller's module, not against an internal temp folder).
func (c *MetaProgrammingTFConfig) ModuleDir() string {
	if c.module == nil {
		return ""
	}
	return c.module.AbsDir
}

func (c *MetaProgrammingTFConfig) RootBlock(address string) *terraform.RootBlock {
	if c.module.TestFile != "" {
		return c.testBlocks[address]
	}
	if strings.HasPrefix(address, "resource.") {
		return c.resourceBlocks[address]
	}
	if strings.HasPrefix(address, "data.") {
		return c.dataBlocks[address]
	}
	if strings.HasPrefix(address, "ephemeral.") {
		return c.ephemeralBlocks[address]
	}
	if strings.HasPrefix(address, "variable.") {
		return c.variableBlocks[address]
	}
	if strings.HasPrefix(address, "local.") {
		return c.localBlocks[address]
	}
	if strings.HasPrefix(address, "output.") {
		return c.outputBlocks[address]
	}
	if strings.HasPrefix(address, "module.") {
		return c.moduleBlocks[address]
	}
	if strings.HasPrefix(address, "moved.") {
		return c.movedBlocks[address]
	}
	if strings.HasPrefix(address, "check.") {
		return c.checkBlocks[address]
	}
	if address == "terraform" {
		return c.terraformBlock
	}
	return nil
}

func LoadMPTFHclBlocks(ignoreUnsupportedBlock bool, dir string) ([]*hclengine.HclBlock, error) {
	fs := filesystem.Fs
	matches, err := afero.Glob(fs, filepath.Join(dir, "*.mptf.hcl"))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no `.mptf.hcl` file found at %s", dir)
	}

	var blocks []*hclengine.HclBlock

	for _, filename := range matches {
		content, fsErr := afero.ReadFile(fs, filename)
		if fsErr != nil {
			err = multierror.Append(err, fsErr)
			continue
		}
		readFile, diag := hclsyntax.ParseConfig(content, filename, hcl.InitialPos)
		if diag.HasErrors() {
			err = multierror.Append(err, diag.Errs()...)
			continue
		}
		writeFile, writeDiag := hclwrite.ParseConfig(content, filename, hcl.InitialPos)
		if writeDiag.HasErrors() {
			err = multierror.Append(err, writeDiag.Errs()...)
			continue
		}
		readBlocks := readFile.Body.(*hclsyntax.Body).Blocks

		writeBlocks := writeFile.Body().Blocks()
		blocks = append(blocks, hclengine.AsHclBlocks(readBlocks, writeBlocks)...)
	}
	if err != nil {
		return nil, err
	}

	var r []*hclengine.HclBlock
	for _, b := range blocks {
		if hclengine.IsBlockTypeWanted(b.Type) {
			r = append(r, b)
			continue
		}
		if !ignoreUnsupportedBlock {
			err = multierror.Append(err, fmt.Errorf("invalid block type: %s %s", b.Type, b.Range().String()))
		}
	}
	return r, err
}

func (c *MetaProgrammingTFConfig) SaveToDisk() error {
	return c.module.SaveToDisk()
}

func ModuleRefs(tfDir string) ([]*TerraformModuleRef, error) {
	moduleManifest := filepath.Join(tfDir, ".terraform", "modules", "modules.json")
	exist, err := afero.Exists(filesystem.Fs, moduleManifest)
	if err != nil {
		return nil, fmt.Errorf("cannot check `modules.json` at %s: %+v", moduleManifest, err)
	}
	if !exist {
		mod, err := NewTerraformRootModuleRef(tfDir)
		if err != nil {
			return nil, err
		}
		return []*TerraformModuleRef{mod}, nil
	}
	var modules = struct {
		Modules []*TerraformModuleRef `json:"Modules"`
	}{}
	manifestJson, err := afero.ReadFile(filesystem.Fs, moduleManifest)
	if err != nil {
		return nil, fmt.Errorf("cannot read `modules.json` at %s: %+v", moduleManifest, err)
	}
	if err = json.Unmarshal(manifestJson, &modules); err != nil {
		return nil, fmt.Errorf("cannot unmarshal `modules.json` at %s: %+v", moduleManifest, err)
	}
	rootDir, err := filepath.Abs(tfDir)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve Terraform root directory %q: %w", tfDir, err)
	}
	for i, m := range modules.Modules {
		if m == nil {
			return nil, fmt.Errorf("cannot load module at index %d: empty module entry", i)
		}
		moduleDir, err := resolveManifestModuleDir(rootDir, m.Dir)
		if err != nil {
			return nil, fmt.Errorf("invalid module directory %q: %w", m.Dir, err)
		}
		m.Dir = moduleDir
		if err := m.Load(); err != nil {
			return nil, fmt.Errorf("cannot load info for %s: %+v", m.Dir, err)
		}
		modules.Modules[i] = m
	}
	return modules.Modules, nil
}

func resolveManifestModuleDir(rootDir, moduleDir string) (string, error) {
	if !filepath.IsLocal(moduleDir) {
		return "", fmt.Errorf("must be a relative path inside the Terraform root")
	}
	resolved := filepath.Clean(filepath.Join(rootDir, moduleDir))
	relative, err := filepath.Rel(rootDir, resolved)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the Terraform root")
	}

	for path := resolved; path != rootDir; path = filepath.Dir(path) {
		info, lstat, err := filesystem.LstatIfPossible(path)
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("cannot inspect module path %q: %w", path, err)
		}
		if err == nil && !lstat {
			return "", fmt.Errorf("cannot verify module path %q is not a symlink", path)
		}
		if err == nil && lstat && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("path contains a symlink")
		}
	}
	return resolved, nil
}

func (c *MetaProgrammingTFConfig) slice(blocks map[string]*terraform.RootBlock) []*terraform.RootBlock {
	var r []*terraform.RootBlock
	for _, b := range blocks {
		r = append(r, b)
	}
	return r
}

func (c *MetaProgrammingTFConfig) AddBlock(filename string, block *hclwrite.Block) error {
	return c.module.AddBlock(filename, block)
}

func (c *MetaProgrammingTFConfig) validateTargetFile(filename string) error {
	if c.module.TestFile == "" && !strings.HasSuffix(filename, ".tf") {
		return fmt.Errorf("target filename %q must end with .tf", filename)
	}
	return c.module.ValidateTargetFile(filename)
}

func groupByAddress(blocks []*terraform.RootBlock) map[string]*terraform.RootBlock {
	r := make(map[string]*terraform.RootBlock)
	for _, b := range blocks {
		r[b.Address] = b
	}
	return r
}
