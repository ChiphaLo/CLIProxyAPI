//go:build !linux && !windows

package gateway

func pipelineCPUSeconds() float64 { return 0 }
