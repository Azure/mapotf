package pkg

import (
	"fmt"
	"github.com/Azure/mapotf/internal/hclengine"
	"strings"
)

var _ Transform = &RemoveBlockContentBlockTransform{}

type RemoveBlockContentBlockTransform struct {
	*hclengine.BaseBlock
	*BaseTransform
	TargetBlockAddress string   `hcl:"target_block_address"`
	Paths              []string `hcl:"paths"`
}

func (r *RemoveBlockContentBlockTransform) Type() string {
	return "remove_block_element"
}

func (r *RemoveBlockContentBlockTransform) Apply() error {
	cfg := r.Config().(*MetaProgrammingTFConfig)
	b := cfg.RootBlock(r.TargetBlockAddress)
	if b == nil {
		return fmt.Errorf("cannot find block: %s", r.TargetBlockAddress)
	}
	for _, path := range r.Paths {
		path = strings.TrimSpace(path)
		b.RemoveContent(path)
	}
	return nil
}
