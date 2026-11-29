package safety

// HasExplicitToolRow reports whether name is a key in toolRegistry. It exists
// only for the external test package (safety_test), which walks the production
// tool registries in internal/tools and internal/coreagent — packages that
// import safety, so the walk cannot live in package safety itself.
//
// It is deliberately a key lookup and not a comparison against ClassifyTool's
// unknown-tool default: an explicit row is the property, and the default's
// shape is not.
func HasExplicitToolRow(name string) bool {
	_, ok := toolRegistry[name]
	return ok
}
