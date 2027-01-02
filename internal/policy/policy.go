package policy

import "example.org/auguard/internal/authn"

type Tool string

const (
	ReadArtifact Tool = "read_artifact"
	HashArtifact Tool = "hash_artifact"
	MarkReviewed Tool = "mark_reviewed"
)

func CanIngest(p authn.Principal) bool {
	return p.Role == authn.Operator || p.Role == authn.Administrator
}

func CanInvoke(p authn.Principal, tool Tool) bool {
	switch tool {
	case ReadArtifact:
		return p.Role == authn.Reader || CanIngest(p)
	case HashArtifact:
		return CanIngest(p)
	default:
		return false
	}
}

func CanRequestApproval(p authn.Principal, tool Tool) bool {
	return p.Role == authn.Operator && tool == MarkReviewed
}

func CanConfirm(p authn.Principal) bool { return p.Role == authn.Administrator }
