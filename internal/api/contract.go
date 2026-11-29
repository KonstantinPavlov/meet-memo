package api

const (
	HeaderUserID   = "X-User-ID"
	HeaderFilename = "X-Filename"
	HeaderTitle    = "X-Title"
	HeaderPart     = "X-Part"
	HeaderChecksum = "X-Content-SHA256"

	HeaderToken      = "X-Token"
	HeaderUserSource = "X-User-Source"
)

type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}
