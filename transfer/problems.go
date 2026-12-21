package transfer

// Problem is one thing worth telling the owner about an entry: it is reported per line or key and never aborts a
// whole import.
type Problem struct {
	Key     string `json:"key,omitempty"`
	Line    int    `json:"line,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// The codes are part of the report the owner and an agent read, so they are stable strings.
const (
	// Reading the bundle.
	CodeInvalidLine      = "invalid_line"
	CodeDuplicateKey     = "duplicate_key"
	CodeBodyCount        = "body_count"
	CodeUnknownType      = "unknown_type"
	CodeUnknownLocale    = "unknown_locale"
	CodeMissingOriginal  = "missing_original"
	CodeOriginalNotDflt  = "original_not_default"
	CodeUnknownField     = "unknown_field"
	CodeInvalidFields    = "invalid_fields"
	CodeMediaFailed      = "media_failed"
	CodeSlugTaken        = "slug_taken"
	CodeTableFlattened   = "table_flattened"
	CodeEmbedLink        = "embed_link"
	CodeHTTPUpgraded     = "http_upgraded"
	CodeListFlattened    = "list_flattened"
	CodeHeadingChanged   = "heading_changed"
	CodeInvalidBlock     = "invalid_block"
	CodeTermsUnavailable = "terms_unavailable"
	CodeTermDefault      = "term_default_created"
	CodeRefMissing       = "ref_missing"
	CodeRedirectQuery    = "redirect_query"
	CodeRedirectRefused  = "redirect_refused"
	CodeEditedSince      = "edited_since_import"
	CodeWriteFailed      = "write_failed"
	CodeFormMissing      = "form_missing"
	CodeMediaNotExported = "media_not_exported"
)
