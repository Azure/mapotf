package pkg

import "github.com/Azure/mapotf/internal/hclengine"

func init() {
	hclengine.RegisterBaseBlock(func() hclengine.BlockType {
		return new(BaseData)
	})
	hclengine.RegisterBaseBlock(func() hclengine.BlockType {
		return new(BaseTransform)
	})
	registerData()
	registerTransform()
}

func registerTransform() {
	hclengine.RegisterBlock(new(UpdateInPlaceTransform))
	hclengine.RegisterBlock(new(NewBlockTransform))
	hclengine.RegisterBlock(new(RemoveBlockTransform))
	hclengine.RegisterBlock(new(RemoveBlockContentBlockTransform))
	hclengine.RegisterBlock(new(RemoveObjectAttributesTransform))
	hclengine.RegisterBlock(new(RenameAttributeOrNestedBlockTransform))
	hclengine.RegisterBlock(new(RegexReplaceExpressionTransform))
	hclengine.RegisterBlock(new(AppendBlockBodyTransform))
	hclengine.RegisterBlock(new(EnsureLocalTransform))
	hclengine.RegisterBlock(new(MoveBlockTransform))
	hclengine.RegisterBlock(new(ReorderAttributesTransform))
	hclengine.RegisterBlock(new(SortBlocksInFileTransform))
}

func registerData() {
	hclengine.RegisterBlock(new(ResourceData))
	hclengine.RegisterBlock(new(ProviderSchemaData))
	hclengine.RegisterBlock(new(TerraformData))
	hclengine.RegisterBlock(new(DataSourceData))
	hclengine.RegisterBlock(new(EphemeralData))
	hclengine.RegisterBlock(new(DataVariable))
	hclengine.RegisterBlock(new(DataOutput))
	hclengine.RegisterBlock(new(DataLocal))
	hclengine.RegisterBlock(new(DataModule))
	hclengine.RegisterBlock(new(DataMoved))
	hclengine.RegisterBlock(new(DataCheck))
	hclengine.RegisterBlock(new(ModuleSourceData))
	hclengine.RegisterBlock(new(TestFileData))
}
