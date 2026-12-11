// Package output renders command results as text or stable JSON.
package output

import (
	"encoding/json"
	"io"
)

// SchemaVersion is included in every JSON document. Increment it only for
// breaking changes to the JSON shape.
const SchemaVersion = 1

// Envelope wraps every JSON document Forge prints.
type Envelope struct {
	SchemaVersion int    `json:"schema_version"`
	Command       string `json:"command"`
	Data          any    `json:"data"`
}

// JSON writes v wrapped in an Envelope, indented, followed by a newline.
func JSON(w io.Writer, command string, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(Envelope{SchemaVersion: SchemaVersion, Command: command, Data: v})
}
