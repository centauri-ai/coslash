package archetype

// These are parser capabilities, not a guess from an empty slice. Cursor IDE
// checkpoints populate edits; OpenCode, Grok and Pi now also capture skills.
type Availability struct{ Commands, Edits, Subagents, Compactions, Skills, Ask, Tools bool }

func ForVendor(agent string) Availability {
	switch agent {
	case "claude", "codex", "opencode":
		return Availability{true, true, true, true, true, true, true}
	case "cursor":
		return Availability{true, true, true, false, false, false, true}
	case "grok":
		return Availability{true, true, true, true, true, false, true}
	case "pi":
		return Availability{true, true, false, true, true, false, true}
	case "agy":
		return Availability{true, true, true, false, false, false, true}
	default:
		return Availability{}
	}
}
