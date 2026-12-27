package sample

import (
	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/config"
)

// The sample's part in the configuration point: one number read under
// SAMPLE_.
const (
	// ConfigPrefix is the prefix of the sample's variables.
	ConfigPrefix = "SAMPLE_"
	// BatchSizeVariable is the sample's one variable: a whole number from
	// BatchSizeMin to BatchSizeMax.
	BatchSizeVariable = "SAMPLE_BATCH_SIZE"
	// BatchSizeDefault is the batch size when the variable is unset or empty.
	BatchSizeDefault = 10
	BatchSizeMin     = 1
	BatchSizeMax     = 100
)

// ConfigPrefix is the prefix of the sample's section.
func (*Extension) ConfigPrefix() string {
	return ConfigPrefix
}

// LoadConfig reads the batch size and refuses one outside its range, naming
// the variable. A refused value is not kept.
func (e *Extension) LoadConfig(r config.Reader) error {
	size := r.Int(BatchSizeVariable, BatchSizeDefault)
	if size < BatchSizeMin || size > BatchSizeMax {
		return config.Invalid(BatchSizeVariable, "the value must be a whole number from 1 to 100")
	}
	e.batchSize.Store(int64(size))
	return nil
}

// BatchSize is the batch size LoadConfig kept, and BatchSizeDefault before
// LoadConfig has kept one.
func (e *Extension) BatchSize() int {
	if size := e.batchSize.Load(); size != 0 {
		return int(size)
	}
	return BatchSizeDefault
}
