package hclengine

type PlanBlock interface {
	Block
	ExecuteDuringPlan() error
}
