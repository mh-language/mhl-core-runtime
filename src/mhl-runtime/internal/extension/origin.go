package extension

// Origin says where an extension comes from. The Registry ranks the providers
// of one kind by it: a more explicit origin shadows a less explicit one.
type Origin int

const (
	// OriginBuiltin is compiled into the mhl binary (RegisterBuiltin).
	OriginBuiltin Origin = iota
	// OriginBundled ships with the runtime distribution, next to the binary,
	// and is trusted through the release's own checksum.
	OriginBundled
	// OriginProject is locked by the project (.mhl/extensions.lock): the
	// user's explicit choice, so it wins.
	OriginProject
)

func (o Origin) String() string {
	switch o {
	case OriginBuiltin:
		return "builtin"
	case OriginBundled:
		return "bundled"
	case OriginProject:
		return "project"
	default:
		return "unknown"
	}
}

// Origined is implemented by an extension that knows its origin. The Registry
// treats an external extension that doesn't as OriginProject.
type Origined interface {
	Origin() Origin
}
