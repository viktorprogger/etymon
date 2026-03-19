package server

import (
	"runtime"
	"time"
)

// PerformanceMetrics contains timing and memory usage information for operations
type PerformanceMetrics struct {
	// Operation details
	Operation string        `json:"operation"`
	StartTime time.Time     `json:"startTime"`
	EndTime   time.Time     `json:"endTime"`
	Duration  time.Duration `json:"duration"`
	
	// Memory usage
	MemoryBefore runtime.MemStats `json:"memoryBefore"`
	MemoryAfter  runtime.MemStats `json:"memoryAfter"`
	MemoryUsed   uint64           `json:"memoryUsed"` // Difference in allocated bytes
	
	// Additional operation-specific metrics
	Additional map[string]interface{} `json:"additional,omitempty"`
}

// NewPerformanceMetrics creates a new metrics collector for an operation
func NewPerformanceMetrics(operation string) *PerformanceMetrics {
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	
	return &PerformanceMetrics{
		Operation:     operation,
		StartTime:     time.Now(),
		MemoryBefore:  memBefore,
		Additional:    make(map[string]interface{}),
	}
}

// Finish marks the operation as completed and calculates final metrics
func (pm *PerformanceMetrics) Finish() {
	pm.EndTime = time.Now()
	pm.Duration = pm.EndTime.Sub(pm.StartTime)
	
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	pm.MemoryAfter = memAfter
	
	// Calculate memory used (difference in allocated bytes)
	if memAfter.Alloc > pm.MemoryBefore.Alloc {
		pm.MemoryUsed = memAfter.Alloc - pm.MemoryBefore.Alloc
	} else {
		pm.MemoryUsed = 0
	}
}

// AddAdditionalMetric adds an operation-specific metric
func (pm *PerformanceMetrics) AddAdditionalMetric(key string, value interface{}) {
	pm.Additional[key] = value
}

// ToMap converts metrics to a map for JSON serialization
func (pm *PerformanceMetrics) ToMap() map[string]interface{} {
	return map[string]interface{}{
		"operation":     pm.Operation,
		"startTime":     pm.StartTime,
		"endTime":       pm.EndTime,
		"durationMs":    pm.Duration.Milliseconds(),
		"memoryBefore": map[string]interface{}{
			"alloc":      pm.MemoryBefore.Alloc,
			"totalAlloc": pm.MemoryBefore.TotalAlloc,
			"sys":        pm.MemoryBefore.Sys,
			"numGC":      pm.MemoryBefore.NumGC,
		},
		"memoryAfter": map[string]interface{}{
			"alloc":      pm.MemoryAfter.Alloc,
			"totalAlloc": pm.MemoryAfter.TotalAlloc,
			"sys":        pm.MemoryAfter.Sys,
			"numGC":      pm.MemoryAfter.NumGC,
		},
		"memoryUsedBytes": pm.MemoryUsed,
		"additional":      pm.Additional,
	}
}
