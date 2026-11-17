package core

// Keychain is the keychain the Core was given (nil when there is none). The encrypted export and import move
// credentials through it; nothing else should need it.
func (c *Core) Keychain() Secrets { return c.secrets }
