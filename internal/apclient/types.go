package apclient

import (
	"errors"
	"fmt"
)

// Sentinel errors for transport, security, and integrity boundaries.
var (
	ErrRedirectBlocked   = errors.New("http redirect rejected to protect credentials")
	ErrIntegrity         = errors.New("integrity verification failed")
	ErrLocalExists       = errors.New("local destination already exists")
	ErrAmbiguousResponse = errors.New("ambiguous or malformed response body")
)

// APIError represents a non-2xx Control Plane HTTP response.
type APIError struct {
	Status            int
	Code              string
	Message           string
	TraceID           string
	RetryAfterSeconds int
	Unstructured      bool
}

func (e *APIError) Error() string {
	if e.Code != "" {
		if e.Message != "" {
			if e.TraceID != "" {
				return fmt.Sprintf("http %d %s: %s (traceId=%s)", e.Status, e.Code, e.Message, e.TraceID)
			}
			return fmt.Sprintf("http %d %s: %s", e.Status, e.Code, e.Message)
		}
		if e.TraceID != "" {
			return fmt.Sprintf("http %d %s (traceId=%s)", e.Status, e.Code, e.TraceID)
		}
		return fmt.Sprintf("http %d %s", e.Status, e.Code)
	}
	return fmt.Sprintf("http %d (unstructured remote error)", e.Status)
}

func (e *APIError) IsUnknown() bool {
	return e.Code == "SANDBOX_OPERATION_UNKNOWN" || e.Status == 502 || e.Status == 504
}

func (e *APIError) IsBusy() bool {
	return e.Status == 409 && e.Code == "SANDBOX_BUSY"
}

func (e *APIError) IsQueueFull() bool {
	return e.Status == 429 && e.Code == "SANDBOX_QUEUE_FULL"
}

func (e *APIError) IsNotFound() bool {
	return e.Status == 404
}

func (e *APIError) IsWriteFenced() bool {
	return e.Status == 409 && e.Code == "SANDBOX_WRITE_FENCED"
}

func (e *APIError) IsGone() bool {
	return e.Status == 410
}

type errorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Status  int    `json:"status"`
		TraceID string `json:"traceId"`
	} `json:"error"`
}

// Public OpenAPI DTOs matching AP baseline-v2.72 contracts/http/control-plane.yaml.

type SandboxRangeLimit struct {
	Default int `json:"default"`
	Min     int `json:"min"`
	Max     int `json:"max"`
}

type SandboxResourceProfile struct {
	Name                string `json:"name"`
	CPUMillis           int64  `json:"cpuMillis"`
	MemoryMiB           int64  `json:"memoryMiB"`
	EphemeralStorageMiB int64  `json:"ephemeralStorageMiB"`
	WorkVolumeMiB       int64  `json:"workVolumeMiB"`
	DaemonStateMiB      int64  `json:"daemonStateMiB"`
}

type SandboxQuotas struct {
	CallerMaxActive int `json:"callerMaxActive"`
	CallerMaxQueued int `json:"callerMaxQueued"`
	GlobalMaxActive int `json:"globalMaxActive"`
	GlobalMaxQueued int `json:"globalMaxQueued"`
}

type SandboxLimits struct {
	QueueTimeoutSeconds          SandboxRangeLimit `json:"queueTimeoutSeconds"`
	ProvisioningTimeoutSeconds   SandboxRangeLimit `json:"provisioningTimeoutSeconds"`
	IdleTimeoutSeconds           SandboxRangeLimit `json:"idleTimeoutSeconds"`
	TTLSeconds                   SandboxRangeLimit `json:"ttlSeconds"`
	ExecTimeoutSeconds           SandboxRangeLimit `json:"execTimeoutSeconds"`
	RetentionHours               int               `json:"retentionHours"`
	UploadDirCompressedMaxBytes  int64             `json:"uploadDirCompressedMaxBytes"`
	UploadDirUncompressedMaxBytes int64            `json:"uploadDirUncompressedMaxBytes"`
	UploadFileMaxBytes           int64             `json:"uploadFileMaxBytes"`
	ExportUncompressedMaxBytes   int64             `json:"exportUncompressedMaxBytes"`
	ExecStdinMaxBytes            int64             `json:"execStdinMaxBytes"`
	ExecWaitMaxMs                int               `json:"execWaitMaxMs"`
	LogTotalRetainedMaxBytes     int64             `json:"logTotalRetainedMaxBytes"`
	LogStreamRetainedMaxBytes    int64             `json:"logStreamRetainedMaxBytes"`
	LogSliceMaxBytes             int64             `json:"logSliceMaxBytes"`
}

type SandboxCapabilities struct {
	ContractVersion        string                   `json:"contractVersion"`
	CallerID               string                   `json:"callerId"`
	ModelCapabilityEnabled bool                     `json:"modelCapabilityEnabled"`
	AllowedNetworks        []string                 `json:"allowedNetworks"`
	ResourceProfiles       []SandboxResourceProfile `json:"resourceProfiles"`
	Quotas                 SandboxQuotas            `json:"quotas"`
	Limits                 SandboxLimits            `json:"limits"`
}

type SandboxTemplate struct {
	Name              string            `json:"name"`
	Platform          string            `json:"platform"`
	ImageDigest       string            `json:"imageDigest"`
	DaemonImageDigest string            `json:"daemonImageDigest"`
	UID               int64             `json:"uid"`
	GID               int64             `json:"gid"`
	DefaultWorkdir    string            `json:"defaultWorkdir"`
	DefaultNetwork    string            `json:"defaultNetwork"`
	ResourceProfile   string            `json:"resourceProfile"`
	DefaultEnv        map[string]string `json:"defaultEnv"`
}

type SandboxTemplateList struct {
	Items []SandboxTemplate `json:"items"`
}

type SandboxTemplateSnapshot struct {
	Name                string `json:"name"`
	Platform            string `json:"platform"`
	ImageDigest         string `json:"imageDigest"`
	DaemonImageDigest   string `json:"daemonImageDigest"`
	UID                 int64  `json:"uid"`
	GID                 int64  `json:"gid"`
	DefaultWorkdir      string `json:"defaultWorkdir"`
	CPUMillis           int64  `json:"cpuMillis"`
	MemoryMiB           int64  `json:"memoryMiB"`
	EphemeralStorageMiB int64  `json:"ephemeralStorageMiB"`
	WorkVolumeMiB       int64  `json:"workVolumeMiB"`
}

type SandboxCreateRequest struct {
	Template                   string            `json:"template"`
	ResourceProfile            string            `json:"resourceProfile,omitempty"`
	Network                    string            `json:"network,omitempty"`
	QueueTimeoutSeconds        int               `json:"queueTimeoutSeconds,omitempty"`
	ProvisioningTimeoutSeconds int               `json:"provisioningTimeoutSeconds,omitempty"`
	IdleTimeoutSeconds         int               `json:"idleTimeoutSeconds,omitempty"`
	TTLSeconds                 int               `json:"ttlSeconds,omitempty"`
	Labels                     map[string]string `json:"labels,omitempty"`
}

type SandboxView struct {
	ID                    string                  `json:"id"`
	CreateKey             string                  `json:"createKey"`
	State                 string                  `json:"state"`
	TerminationReason     *string                 `json:"terminationReason"`
	WriteFenced           bool                    `json:"writeFenced"`
	Network               string                  `json:"network"`
	ResourceProfile       string                  `json:"resourceProfile"`
	TemplateSnapshot      SandboxTemplateSnapshot `json:"templateSnapshot"`
	Labels                map[string]string       `json:"labels"`
	PodUID                *string                 `json:"podUid"`
	CreatedAt             string                  `json:"createdAt"`
	QueueDeadlineAt       string                  `json:"queueDeadlineAt"`
	DequeuedAt            *string                 `json:"dequeuedAt"`
	ReadyAt               *string                 `json:"readyAt"`
	DeadlineAt            *string                 `json:"deadlineAt"`
	IdleTimeoutSeconds    int                     `json:"idleTimeoutSeconds"`
	ExecMaxTimeoutSeconds *int                    `json:"execMaxTimeoutSeconds"`
	CancelRequestedAt     *string                 `json:"cancelRequestedAt"`
	TerminatedAt          *string                 `json:"terminatedAt"`
	RetentionExpiresAt    *string                 `json:"retentionExpiresAt"`
	ContentAvailable      bool                    `json:"contentAvailable"`
}

func (s SandboxView) IsTerminal() bool {
	return s.State == "terminated" || s.State == "cancelled"
}

type SandboxCreateKeyLookup struct {
	CreateKey          string      `json:"createKey"`
	RequestFingerprint string      `json:"requestFingerprint"`
	Sandbox            SandboxView `json:"sandbox"`
}

type SandboxList struct {
	Items      []SandboxView `json:"items"`
	NextCursor *string       `json:"nextCursor"`
}

type ListSandboxesParams struct {
	State  string
	Labels []string // Each element formatted as "key:value"
	Limit  int
	Cursor string
}

type SandboxUploadReceipt struct {
	SandboxID          string  `json:"sandboxId"`
	UploadKey          string  `json:"uploadKey"`
	RequestFingerprint string  `json:"requestFingerprint"`
	Mode               string  `json:"mode"`
	Target             string  `json:"target"`
	ContentSHA256      string  `json:"contentSha256"`
	Status             string  `json:"status"`
	Source             *string `json:"source"`
	CompressedBytes    int64   `json:"compressedBytes"`
	UncompressedBytes  int64   `json:"uncompressedBytes"`
	EntryCount         int     `json:"entryCount"`
	CommittedAt        *string `json:"committedAt"`
	ErrorCode          *string `json:"errorCode"`
	ContentAvailable   bool    `json:"contentAvailable"`
}

type SandboxExportRequest struct {
	Paths   []string `json:"paths"`
	Exclude []string `json:"exclude,omitempty"`
	Format  string   `json:"format,omitempty"`
}

type SandboxExportManifestEntry struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	Mode       string `json:"mode"`
	SHA256     string `json:"sha256,omitempty"`
	LinkTarget string `json:"linkTarget,omitempty"`
}

type SandboxExportManifest struct {
	ManifestVersion   string                       `json:"manifestVersion"`
	Complete          bool                         `json:"complete"`
	Source            string                       `json:"source"`
	SandboxID         string                       `json:"sandboxId"`
	PodUID            string                       `json:"podUid"`
	ExportedAt        string                       `json:"exportedAt"`
	ArchiveSHA256     string                       `json:"archiveSha256"`
	ArchiveBytes      int64                        `json:"archiveBytes"`
	UncompressedBytes int64                        `json:"uncompressedBytes"`
	EntryCount        int                          `json:"entryCount"`
	Entries           []SandboxExportManifestEntry `json:"entries"`
}

type ExportDownloadResult struct {
	ArchivePath   string
	ArchiveBytes  int64
	ArchiveSHA256 string
	ManifestRaw   []byte
	Manifest      SandboxExportManifest
}

type DownloadFileResult struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
}

type SandboxExecRequest struct {
	Argv           []string          `json:"argv"`
	Cwd            string            `json:"cwd,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	StdinBase64    string            `json:"stdinBase64,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	InjectGateway  bool              `json:"injectGateway,omitempty"`
}

type SandboxExecKillRequest struct {
	GracePeriodSeconds *int `json:"gracePeriodSeconds,omitempty"`
}

type SandboxExecList struct {
	Items      []SandboxExecView `json:"items"`
	NextCursor *string           `json:"nextCursor"`
}

type SandboxExecView struct {
	ExecID              string  `json:"execId"`
	SandboxID           string  `json:"sandboxId"`
	OpKey               string  `json:"opKey"`
	RequestFingerprint  string  `json:"requestFingerprint"`
	Cwd                 string  `json:"cwd"`
	TimeoutSeconds      int     `json:"timeoutSeconds"`
	InjectGateway       bool    `json:"injectGateway"`
	Status              string  `json:"status"`
	Source              string  `json:"source"`
	ExitCode            *int    `json:"exitCode"`
	Signal              *int    `json:"signal"`
	TimedOut            bool    `json:"timedOut"`
	TerminatedBy        *string `json:"terminatedBy"`
	StdoutBytes         int64   `json:"stdoutBytes"`
	StdoutRetainedBytes int64   `json:"stdoutRetainedBytes"`
	StdoutTruncated     bool    `json:"stdoutTruncated"`
	StderrBytes         int64   `json:"stderrBytes"`
	StderrRetainedBytes int64   `json:"stderrRetainedBytes"`
	StderrTruncated     bool    `json:"stderrTruncated"`
	ReapClean           *bool   `json:"reapClean"`
	CreatedAt           string  `json:"createdAt"`
	StartedAt           *string `json:"startedAt"`
	FinishedAt          *string `json:"finishedAt"`
	ErrorCode           *string `json:"errorCode"`
	ContentAvailable    bool    `json:"contentAvailable"`
	WaitTimedOut        bool    `json:"waitTimedOut"`
}

func (e SandboxExecView) IsTerminal() bool {
	switch e.Status {
	case "succeeded", "failed", "timed_out", "cancelled", "not_started", "lost":
		return true
	default:
		return false
	}
}

type LogSlice struct {
	Stream       string
	Offset       int64
	NextOffset   int64
	TotalBytes   int64
	EmittedBytes int64
	Truncated    bool
	EOF          bool
	SliceSHA256  string
	Source       string
	Data         []byte
}
