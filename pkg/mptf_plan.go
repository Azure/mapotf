package pkg

import (
	"fmt"
	"github.com/Azure/mapotf/internal/hclengine"
	"strings"
)

var _ hclengine.Plan = &MetaProgrammingTFPlan{}

func RunMetaProgrammingTFPlan(c *MetaProgrammingTFConfig) (*MetaProgrammingTFPlan, error) {
	if err := c.RunPlan(); err != nil {
		return nil, err
	}
	plan := &MetaProgrammingTFPlan{
		c: c,
	}
	plan.Transforms = append(plan.Transforms, hclengine.Blocks[Transform](c)...)
	return plan, nil
}

type MetaProgrammingTFPlan struct {
	c          *MetaProgrammingTFConfig
	Transforms []Transform
}

func (m *MetaProgrammingTFPlan) String() string {
	sb := strings.Builder{}
	for _, t := range m.Transforms {
		// Transform bodies may contain resolved secrets, so plans expose addresses only.
		fmt.Fprintf(&sb, "%s would be applied\n", t.Address())
		sb.WriteString("\n---\n")
	}
	return sb.String()
}

func (m *MetaProgrammingTFPlan) Apply() error {
	var err error
	addresses := make(map[string]struct{})
	for _, transform := range m.Transforms {
		addresses[transform.Address()] = struct{}{}
	}
	if err = hclengine.Traverse[Transform](m.c.BaseConfig, func(b Transform) error {
		if _, ok := addresses[b.Address()]; !ok {
			return nil
		}
		if err := hclengine.Decode(b); err != nil {
			return fmt.Errorf("%s(%s) decode error: %+v", b.Address(), b.HclBlock().Range().String(), err)
		}
		return nil
	}); err != nil {
		return err
	}

	if err = validateReorderComposition(m.Transforms); err != nil {
		return err
	}

	if err = hclengine.Traverse[Transform](m.c.BaseConfig, func(b Transform) error {
		if _, ok := addresses[b.Address()]; !ok {
			return nil
		}
		return b.Apply()
	}); err != nil {
		return fmt.Errorf("errors applying transforms: %+v", err)
	}
	if err = m.c.SaveToDisk(); err != nil {
		return fmt.Errorf("errors saving changes: %+v", err)
	}

	return nil
}
