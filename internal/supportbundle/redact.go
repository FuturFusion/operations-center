package supportbundle

import (
	"encoding/json"

	"github.com/FuturFusion/operations-center/internal/util/redact"
)

// redactJournal returns the journal entries with the secrets replaced, the same way as in the JSON of the journal.
func redactJournal(entries []map[string]any) ([]map[string]any, error) {
	content, err := redact.JSON(entries)
	if err != nil {
		return nil, err
	}

	var result []map[string]any
	err = json.Unmarshal(content, &result)
	if err != nil {
		return nil, err
	}

	return result, nil
}
