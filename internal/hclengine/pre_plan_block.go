package hclengine

type PrePlanBlock interface {
	ExecuteBeforePlan() error
}
