package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/OutsrYingq/apsbx/internal/apclient"
)

const (
	ExitOK            = 0
	ExitInternal      = 1
	ExitInvalidArg    = 2
	ExitAuthForbidden = 3
	ExitNotFound      = 4
	ExitConflictLimit = 5
	ExitGone          = 6
	ExitIntegrityIO   = 7
	ExitUnknown       = 10
)

// ErrorOutput is the stable machine-readable error envelope printed to stdout.
type ErrorOutput struct {
	OK                bool     `json:"ok"`
	Op                string   `json:"op"`
	Category          string   `json:"category"`
	HTTPStatus        int      `json:"httpStatus,omitempty"`
	ErrorCode         string   `json:"errorCode,omitempty"`
	Message           string   `json:"message"`
	TraceID           string   `json:"traceId,omitempty"`
	RetrySafe         bool     `json:"retrySafe"`
	RetryAfterSeconds int      `json:"retryAfterSeconds,omitempty"`
	SandboxID         string   `json:"sandboxId,omitempty"`
	CreateKey         string   `json:"createKey,omitempty"`
	UploadKey         string   `json:"uploadKey,omitempty"`
	OpKey             string   `json:"opKey,omitempty"`
	ExecID            string   `json:"execId,omitempty"`
	WriteFenced       bool     `json:"writeFenced,omitempty"`
	SandboxPreserved  bool     `json:"sandboxPreserved,omitempty"`
	DeadlineAt        string   `json:"deadlineAt,omitempty"`
	NextAction        string   `json:"nextAction,omitempty"`
	NextCommand       []string `json:"nextCommand,omitempty"`
}

type errorHint struct {
	SandboxID        string
	CreateKey        string
	UploadKey        string
	OpKey            string
	ExecID           string
	MutatingWrite    bool
	SandboxPreserved bool
	DeadlineAt       string
	RemotePath       string
	OutDir           string
	ContextArgs      []string
}

func writeJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return ExitInternal
	}
	return ExitOK
}

func (a *App) emitSuccess(v any) int {
	return writeJSON(a.Stdout, v)
}

func (a *App) emitUsageError(op, msg string) int {
	out := ErrorOutput{
		OK:        false,
		Op:        op,
		Category:  "invalid_argument",
		ErrorCode: "INVALID_ARGUMENT",
		Message:   msg,
		RetrySafe: false,
	}
	_ = writeJSON(a.Stdout, out)
	return ExitInvalidArg
}

func (a *App) emitError(op string, err error, hint errorHint) int {
	code, out := classifyError(op, err, hint)
	_ = writeJSON(a.Stdout, out)
	return code
}

func classifyError(op string, err error, hint errorHint) (int, ErrorOutput) {
	out := ErrorOutput{
		OK:               false,
		Op:               op,
		Message:          sanitizeErrorMessage(err.Error()),
		SandboxID:        hint.SandboxID,
		CreateKey:        hint.CreateKey,
		UploadKey:        hint.UploadKey,
		OpKey:            hint.OpKey,
		ExecID:           hint.ExecID,
		SandboxPreserved: hint.SandboxPreserved,
		DeadlineAt:       hint.DeadlineAt,
	}

	if errors.Is(err, apclient.ErrRedirectBlocked) {
		out.Category = "auth_or_forbidden"
		out.ErrorCode = "REDIRECT_BLOCKED"
		out.NextAction = "check_base_url"
		return ExitAuthForbidden, out
	}

	if errors.Is(err, apclient.ErrLocalExists) {
		out.Category = "integrity_or_io"
		out.ErrorCode = "LOCAL_FILE_EXISTS"
		out.NextAction = "choose_new_output_or_pass_overwrite"
		return ExitIntegrityIO, out
	}

	if errors.Is(err, apclient.ErrIntegrity) {
		out.Category = "integrity_or_io"
		out.ErrorCode = "INTEGRITY_VERIFICATION_FAILED"
		if hint.SandboxPreserved {
			out.NextAction = "retry_read_without_deleting_sandbox"
		}
		return ExitIntegrityIO, out
	}

	var apiErr *apclient.APIError
	if errors.As(err, &apiErr) {
		out.HTTPStatus = apiErr.Status
		out.ErrorCode = apiErr.Code
		out.TraceID = apiErr.TraceID
		out.RetryAfterSeconds = apiErr.RetryAfterSeconds
		if apiErr.Message != "" {
			out.Message = apiErr.Message
		}

		// Unknown / ambiguous outcome: ONLY mutating writes enter write-fenced unknown recovery.
		// Read operations (download, export, logs, wait, inspect, list) hitting 502/504/SANDBOX_OPERATION_UNKNOWN
		// have no idempotency key and do NOT trigger write fences; direct the caller to retry the read cleanly.
		if apiErr.IsUnknown() {
			if hint.MutatingWrite {
				out.Category = "unknown"
				out.RetrySafe = false
				if apiErr.Code == "SANDBOX_OPERATION_UNKNOWN" {
					out.WriteFenced = true
				}
				attachRecoverHint(&out, hint)
				return ExitUnknown, out
			}
			out.RetrySafe = true
			out.WriteFenced = false
			if hint.SandboxPreserved {
				out.Category = "integrity_or_io"
				out.NextAction = "retry_read_without_deleting_sandbox"
				return ExitIntegrityIO, out
			}
			out.Category = "internal"
			out.NextAction = "retry_read"
			return ExitInternal, out
		}

		switch apiErr.Status {
		case 400:
			out.Category = "invalid_argument"
			return ExitInvalidArg, out
		case 401, 403:
			out.Category = "auth_or_forbidden"
			if apiErr.Status == 401 {
				out.NextAction = "check_sandbox_token"
			} else {
				out.NextAction = "check_caller_capabilities"
				out.NextCommand = prependContextArgs([]string{"apsbx", "doctor"}, hint.ContextArgs)
			}
			return ExitAuthForbidden, out
		case 404:
			out.Category = "not_found"
			return ExitNotFound, out
		case 408:
			out.Category = "conflict_or_limit"
			out.NextAction = "check_upload_key_or_use_new_key"
			return ExitConflictLimit, out
		case 409:
			out.Category = "conflict_or_limit"
			switch apiErr.Code {
			case "SANDBOX_BUSY":
				out.RetrySafe = true
				out.NextAction = "retry_same_key"
			case "SANDBOX_WRITE_FENCED":
				out.WriteFenced = true
				out.RetrySafe = false
				attachRecoverHint(&out, hint)
			case "SANDBOX_UPLOAD_IN_PROGRESS":
				out.RetrySafe = false
				attachRecoverHint(&out, hint)
			case "SANDBOX_UPLOAD_KEY_FAILED":
				out.RetrySafe = false
				out.NextAction = "fix_input_and_use_new_key"
			case "SANDBOX_UPLOAD_TARGET_EXISTS":
				out.RetrySafe = false
				out.NextAction = "use_file_mode_or_new_target"
			}
			return ExitConflictLimit, out
		case 410:
			out.Category = "gone"
			return ExitGone, out
		case 413, 415, 416:
			out.Category = "conflict_or_limit"
			return ExitConflictLimit, out
		case 422:
			switch apiErr.Code {
			case "SANDBOX_INTERNET_CAPABILITY_DISABLED", "SANDBOX_MODEL_CAPABILITY_DISABLED", "SANDBOX_INJECT_GATEWAY_DISALLOWED":
				out.Category = "auth_or_forbidden"
				out.NextAction = "check_allowed_networks"
				out.NextCommand = prependContextArgs([]string{"apsbx", "doctor"}, hint.ContextArgs)
				return ExitAuthForbidden, out
			default:
				out.Category = "conflict_or_limit"
				return ExitConflictLimit, out
			}
		case 429:
			out.Category = "conflict_or_limit"
			out.RetrySafe = true
			out.NextAction = "retry_same_key"
			return ExitConflictLimit, out
		case 503:
			if op == "download" && apiErr.Code == "SANDBOX_UNAVAILABLE" && hint.SandboxID != "" && hint.RemotePath != "" {
				out.Category = "conflict_or_limit"
				out.NextAction = "use_export"
				outDir := hint.OutDir
				if outDir == "" {
					outDir = "./sandbox-outputs"
				}
				out.NextCommand = prependContextArgs([]string{"apsbx", "export", "--sandbox", hint.SandboxID, "--path", hint.RemotePath, "--out-dir", outDir}, hint.ContextArgs)
				return ExitConflictLimit, out
			}
			if hint.MutatingWrite {
				out.Category = "unknown"
				out.RetrySafe = false
				attachRecoverHint(&out, hint)
				return ExitUnknown, out
			}
			out.Category = "internal"
			return ExitInternal, out
		default:
			out.Category = "internal"
			return ExitInternal, out
		}
	}

	// Transport timeout/disconnect or malformed 2xx receipt during a mutating POST is always UNKNOWN
	// (never safe to invent a new key or mark the remote write as definitively failed).
	if hint.MutatingWrite && (errors.Is(err, apclient.ErrAmbiguousResponse) || isTransportOrContextErr(err)) {
		out.Category = "unknown"
		if errors.Is(err, apclient.ErrAmbiguousResponse) {
			out.ErrorCode = "AMBIGUOUS_RESPONSE_UNKNOWN"
		} else {
			out.ErrorCode = "TRANSPORT_UNKNOWN"
		}
		out.RetrySafe = false
		attachRecoverHint(&out, hint)
		return ExitUnknown, out
	}

	out.Category = "internal"
	return ExitInternal, out
}

func isTransportOrContextErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "timeout")
}

func prependContextArgs(cmd, ctxArgs []string) []string {
	if len(ctxArgs) == 0 || len(cmd) < 2 {
		return cmd
	}
	out := make([]string, 0, len(cmd)+len(ctxArgs))
	out = append(out, cmd[:2]...)
	out = append(out, ctxArgs...)
	out = append(out, cmd[2:]...)
	return out
}

func attachRecoverHint(out *ErrorOutput, hint errorHint) {
	out.NextAction = "inspect_by_key"
	switch {
	case hint.CreateKey != "":
		out.NextCommand = prependContextArgs([]string{"apsbx", "recover", "--create-key", hint.CreateKey}, hint.ContextArgs)
	case hint.SandboxID != "" && hint.UploadKey != "":
		out.NextCommand = prependContextArgs([]string{"apsbx", "recover", "--sandbox", hint.SandboxID, "--upload-key", hint.UploadKey}, hint.ContextArgs)
	case hint.SandboxID != "" && hint.OpKey != "":
		out.NextCommand = prependContextArgs([]string{"apsbx", "recover", "--sandbox", hint.SandboxID, "--exec-key", hint.OpKey}, hint.ContextArgs)
	case hint.SandboxID != "":
		out.NextCommand = prependContextArgs([]string{"apsbx", "inspect", "--sandbox", hint.SandboxID}, hint.ContextArgs)
	}
}

func sanitizeErrorMessage(msg string) string {
	// Defensive guard: never echo Bearer tokens if anything ever formatted a header.
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "bearer ") {
		return "transport or authorization error (redacted)"
	}
	return msg
}

func (a *App) progressf(quiet bool, format string, args ...any) {
	if quiet || a.Stderr == nil {
		return
	}
	_, _ = fmt.Fprintf(a.Stderr, format+"\n", args...)
}
