package parser

import "encoding/json"

// DecodeDSHEvidence expands a physical record with the same codec used by sync.
// The caller keeps the original line, including fields from newer formats.
func DecodeDSHEvidence(line []byte) ([]json.RawMessage, error) {
	events, err := decodeDeepSeekHarnessRecord(line)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(events))
	for _, e := range events {
		b, err := json.Marshal(struct {
			Type string          `json:"type"`
			Time int64           `json:"time"`
			Data json.RawMessage `json:"data"`
		}{e.Type, e.Time, json.RawMessage(e.Data)})
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}
