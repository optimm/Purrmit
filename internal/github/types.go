package github

import "github.com/optimm/Purrmit/internal/plan"

type Request struct {
	Action   string
	Resource plan.Resource
	Head     string
	Page     int
}

type Response struct {
	Title     string
	Head      string
	Draft     bool
	Checks    []Check
	More      bool
	Retryable bool
}

type Check struct {
	Name   string
	Status string
}

type Adapter interface {
	Do(Request) (Response, error)
}
