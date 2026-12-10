package postgres

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/amirzre/loom/internal/core"
	"github.com/jackc/pgx/v5/pgproto3"
)

// captureBindParameters copies values before pgproto3 reuses its receive
// storage. The 4096-byte budget applies to retained representations, including
// base64 expansion.
func captureBindParameters(bind *pgproto3.Bind) []core.QueryParameter {
	count := min(len(bind.Parameters), 32)
	result := make([]core.QueryParameter, count)
	remaining := 4096

	for i := range result {
		value := bind.Parameters[i]

		binary := false
		if len(bind.ParameterFormatCodes) == 1 {
			binary = bind.ParameterFormatCodes[0] == 1
		} else if i < len(bind.ParameterFormatCodes) {
			binary = bind.ParameterFormatCodes[i] == 1
		}

		parameter := core.QueryParameter{Binary: binary, Null: value == nil}
		if binary {
			n := min(len(value), (remaining/4)*3)
			parameter.Value = base64.StdEncoding.EncodeToString(value[:n])
			parameter.Truncated = n < len(value)
		} else {
			n := min(len(value), remaining)
			parameter.Truncated = n < len(value)

			text := string(value[:n])
			if !utf8.ValidString(text) {
				text = strings.ToValidUTF8(text, "")
				parameter.Truncated = true
			}
			parameter.Value = text
		}

		remaining -= len(parameter.Value)
		result[i] = parameter
	}

	if count > 0 && len(bind.Parameters) > count {
		result[count-1].Truncated = true
	}
	return result
}

// parameterBytes reports the retained size of a parameter snapshot.
func parameterBytes(values []core.QueryParameter) int {
	total := 0
	for _, value := range values {
		total += len(value.Value)
	}
	return total
}

// portalParameters returns the parameters bound to a portal, including a Bind
// that is still pending in the current pipeline.
func (s *session) portalParameters(name string) []core.QueryParameter {
	for i := len(s.pending) - 1; i >= 0; i-- {
		if s.pending[i].kind == 'B' && s.pending[i].name == name {
			return s.pending[i].parameters
		}
	}
	return s.parameters[name]
}
