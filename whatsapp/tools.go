package whatsapp

// ToolResult is the outcome of executing one tool call.
type ToolResult struct {
	Name        string
	OK          bool
	Denied      bool
	Pending     bool  // true: awaiting owner approval; NOT executed
	PendingID   string // id to approve/deny via !confirm/!deny
	Error       string
	Result      interface{}
	Content     string // pre-formatted text fed back to the model
}
