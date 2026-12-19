package uncworker

import "errors"

// ReasonCode identifies why a WSL document is read-only (design 02 §5).
type ReasonCode string

const (
	ReasonBoundaryCheckFailed         ReasonCode = "boundary_check_failed"
	ReasonAttributesUnavailable       ReasonCode = "attributes_unavailable"
	ReasonAttributesMissing           ReasonCode = "attributes_missing"
	ReasonConfigurationNotAllowlisted ReasonCode = "configuration_not_allowlisted"
)

var errAttributesUnavailable = errors.New("share or volume attributes unavailable")

// ShareAttributes identifies a share/volume configuration via read-only queries (ADR-004).
type ShareAttributes struct {
	Provider        string `json:"provider"`
	ProviderVersion string `json:"provider_version"`
	FileSystem      string `json:"file_system"`
}

func (a ShareAttributes) complete() bool {
	return a.Provider != "" && a.ProviderVersion != "" && a.FileSystem != ""
}

// Capability reports the edit capability decided by the worker for one target.
type Capability struct {
	Editable   bool       `json:"editable"`
	ReasonCode ReasonCode `json:"reason_code,omitempty"`
}

// productAllowlist stays empty until M-WSL records a guaranteed configuration (ADR-004).
var productAllowlist = []ShareAttributes{}

// AttributeQuery reads share/volume attributes for a boundary-verified target without writing.
type AttributeQuery func(target VerifiedTarget) (ShareAttributes, error)

// evaluateCapability applies the design 02 §5 order after the boundary check has passed.
func evaluateCapability(attrs ShareAttributes, queryErr error, allowlist []ShareAttributes) Capability {
	if queryErr != nil {
		return Capability{ReasonCode: ReasonAttributesUnavailable}
	}
	if !attrs.complete() {
		return Capability{ReasonCode: ReasonAttributesMissing}
	}
	for _, allowed := range allowlist {
		if allowed == attrs {
			return Capability{Editable: true}
		}
	}
	return Capability{ReasonCode: ReasonConfigurationNotAllowlisted}
}

func capabilityDeniedError(code ReasonCode) error {
	return &ProtocolError{Code: ErrCodeCapabilityDenied, Message: string(code)}
}

// CapabilityReason extracts the design 02 §5 reason code from a worker error, if any.
func CapabilityReason(err error) (ReasonCode, bool) {
	var protoErr *ProtocolError
	if !errors.As(err, &protoErr) {
		return "", false
	}
	switch protoErr.Code {
	case ErrCodeCapabilityDenied:
		return ReasonCode(protoErr.Message), true
	case ErrCodeBoundaryDenied, ErrCodeNotInitialized, ErrCodeBoundaryUnconfigured:
		return ReasonBoundaryCheckFailed, true
	default:
		return "", false
	}
}
