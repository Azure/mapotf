package hclengine

type ApplyBlock interface {
	Block
	Apply() error
}
