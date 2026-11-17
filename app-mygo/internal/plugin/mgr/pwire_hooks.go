package mgr

// SandboxFor is what the process runner asks before it starts a plugin: the sandbox the manifest wants ("strict" or
// "") and whether to refuse when isolation is not possible (never: the runner reports "not isolated" in its notes).
func (m *Manager) SandboxFor(id string) (string, bool) {
	e, err := m.get(id)
	if err != nil || e.m == nil {
		return "", false
	}
	if e.m.Sandbox == "strict" {
		return "strict", false
	}
	return "", false
}
