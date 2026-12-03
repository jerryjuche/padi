package telegram

// CommandMenu is the published chat menu. Names are lowercase a-z0-9_ and at
// most 32 characters; descriptions stay under 256 characters, per the Bot API.
func CommandMenu() []BotCommand {
	return []BotCommand{
		{Command: "plan", Description: "Generate a read-only execution plan before modifying files"},
		{Command: "build", Description: "Execute an approved plan or run a coding task"},
		{Command: "research", Description: "Run live web research with cited sources"},
		{Command: "connector", Description: "Connect or manage GitHub, Supabase, Canva, Slack, Gmail"},
		{Command: "preview", Description: "Open the latest live preview URL"},
		{Command: "diff", Description: "Download or inspect the latest workspace patch"},
		{Command: "undo", Description: "Revert the last unpushed workspace commit"},
		{Command: "status", Description: "Show the active session, router health and token usage"},
		{Command: "clean", Description: "Delete recent transient bot status messages"},
		{Command: "cancel", Description: "Abort the currently running task"},
	}
}
