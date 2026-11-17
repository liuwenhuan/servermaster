package actions

// Domain files register their actions from init(): `func init() { register(func() []Action { return …}) }`.
// Default builds a registry of all of them, so adding a domain touches no shared file.

var builders []func() []Action

func register(f func() []Action) { builders = append(builders, f) }

// Default returns the registry of every action of the app.
func Default(env *Env) *Registry {
	r := New(env)
	for _, b := range builders {
		r.Register(b()...)
	}
	return r
}
