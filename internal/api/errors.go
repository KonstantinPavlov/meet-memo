package api

type Fault struct {
	Code    string
	Message string
	Details map[string]any
}

func (f *Fault) Error() string { return f.Code + ": " + f.Message }

func (f *Fault) Status() int {
	switch f.Code {
	case "not_found":
		return 404
	case "invalid_argument", "checksum_mismatch":
		return 400
	case "duplicate_file", "position_taken", "meeting_failed", "retry_not_allowed", "not_ready", "no_materials":
		return 409
	case "provider_failed", "worker_unavailable":
		return 502
	case "provider_timeout":
		return 504
	default:
		return 500
	}
}

func NotFound() *Fault {
	return &Fault{Code: "not_found", Message: "meeting not found"}
}

func Conflict(code, message string, details map[string]any) *Fault {
	return &Fault{Code: code, Message: message, Details: details}
}
