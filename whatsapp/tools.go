package whatsapp

// ToolResult is the outcome of executing one tool call.
type ToolResult struct {
	Name    string
	OK      bool
	Denied  bool
	Error   string
	Result  interface{}
	Content string // pre-formatted text fed back to the model
}
