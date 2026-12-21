package domain

// Permission says whether a tool only reads or can change the site.
type Permission int

// Tool permissions. The zero value is invalid on purpose.
const (
	PermissionReadOnly Permission = iota + 1
	PermissionMutating
)

// Approval is the user's policy for tools that need approval.
type Approval int

// Approval policies. The zero value is the safest one.
const (
	ApprovalReadOnly Approval = iota
	ApprovalConfirm
	ApprovalAuto
)

// String returns the text form of a: "read-only", "confirm" or "auto".
func (a Approval) String() string {
	switch a {
	case ApprovalReadOnly:
		return "read-only"
	case ApprovalConfirm:
		return "confirm"
	case ApprovalAuto:
		return "auto"
	default:
		return "unknown"
	}
}
