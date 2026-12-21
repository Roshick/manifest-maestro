package helm

import "fmt"

type ChartReferenceInvalidError struct{}

func NewChartReferenceInvalidError() *ChartReferenceInvalidError {
	return &ChartReferenceInvalidError{}
}

func (e *ChartReferenceInvalidError) Error() string {
	return "Helm chart reference is neither a valid Helm chart repository nor a Git repository path chart reference"
}

type ChartBuildError struct {
	err error
}

func NewChartBuildError(err error) *ChartBuildError {
	return &ChartBuildError{
		err: err,
	}
}

func (e *ChartBuildError) Error() string {
	return fmt.Sprintf("failed to build Helm chart: %v", e.err)
}

func (e *ChartBuildError) Unwrap() error {
	return e.err
}

type ChartRenderError struct {
	err error
}

func NewChartRenderError(err error) *ChartRenderError {
	return &ChartRenderError{
		err: err,
	}
}

func (e *ChartRenderError) Error() string {
	return fmt.Sprintf("failed to render Helm chart: %v", e.err)
}

func (e *ChartRenderError) Unwrap() error {
	return e.err
}
