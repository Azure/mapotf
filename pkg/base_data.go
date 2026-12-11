package pkg

import "github.com/Azure/mapotf/internal/hclengine"

type Data interface {
	hclengine.PlanBlock
	Data()
}

type BaseData struct{}

func (bd *BaseData) BlockType() string {
	return "data"
}

func (bd *BaseData) Data() {}

func (rd *BaseData) AddressLength() int { return 3 }

func (bd *BaseData) CanExecutePrePlan() bool {
	return false
}
