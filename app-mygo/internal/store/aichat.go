package store

import (
	"context"
	"strings"
	"time"
)

// AIChat is one assistant conversation as the user saw it. It stays on this computer; Body is the JSON of the
// messages (the GUI's own format), Search the plain text of them for the search box.
type AIChat struct {
	ID         string
	ScopeKey   string
	ScopeKind  int
	ScopeLabel string
	Hosts      string
	Title      string
	Search     string
	Body       string
	Created    time.Time
	Updated    time.Time
}

// SaveAIChat inserts or replaces a conversation.
func (s *Store) SaveAIChat(ctx context.Context, c AIChat) error {
	if c.Created.IsZero() {
		c.Created = time.Now()
	}
	if c.Updated.IsZero() {
		c.Updated = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ai_chat(id, scope_key, scope_kind, scope_label, hosts, title, search, body, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET scope_label=excluded.scope_label, hosts=excluded.hosts, title=excluded.title,
			search=excluded.search, body=excluded.body, updated_at=excluded.updated_at`,
		c.ID, c.ScopeKey, c.ScopeKind, c.ScopeLabel, c.Hosts, c.Title, c.Search, c.Body, c.Created.Unix(), c.Updated.Unix())
	return err
}

const aiChatCols = `id, scope_key, scope_kind, scope_label, hosts, title, search, body, created_at, updated_at`

func scanAIChat(sc interface{ Scan(...any) error }) (AIChat, error) {
	var c AIChat
	var cr, up int64
	err := sc.Scan(&c.ID, &c.ScopeKey, &c.ScopeKind, &c.ScopeLabel, &c.Hosts, &c.Title, &c.Search, &c.Body, &cr, &up)
	c.Created, c.Updated = time.Unix(cr, 0), time.Unix(up, 0)
	return c, err
}

// LatestAIChat is the most recently updated conversation of a scope ("" ID when there is none).
func (s *Store) LatestAIChat(ctx context.Context, scopeKey string) (AIChat, error) {
	c, err := scanAIChat(s.db.QueryRowContext(ctx, `SELECT `+aiChatCols+` FROM ai_chat WHERE scope_key = ? ORDER BY updated_at DESC, rowid DESC LIMIT 1`, scopeKey))
	if err != nil && strings.Contains(err.Error(), "no rows") {
		return AIChat{}, nil
	}
	return c, err
}

// AIChatByID returns one conversation.
func (s *Store) AIChatByID(ctx context.Context, id string) (AIChat, error) {
	return scanAIChat(s.db.QueryRowContext(ctx, `SELECT `+aiChatCols+` FROM ai_chat WHERE id = ?`, id))
}

// SearchAIChats lists conversations, newest first, whose title, hosts, scope or text contain every word of query
// (all of them when query is empty). The body is left out of the rows to keep the list light.
func (s *Store) SearchAIChats(ctx context.Context, query string, limit int) ([]AIChat, error) {
	return s.searchAIChats(ctx, query, limit, false)
}

// SearchAIChatsWithBody is SearchAIChats with the bodies (the history of sent messages reads them).
func (s *Store) SearchAIChatsWithBody(ctx context.Context, query string, limit int) ([]AIChat, error) {
	return s.searchAIChats(ctx, query, limit, true)
}

func (s *Store) searchAIChats(ctx context.Context, query string, limit int, body bool) ([]AIChat, error) {
	q := `SELECT id, scope_key, scope_kind, scope_label, hosts, title, search, '' , created_at, updated_at FROM ai_chat`
	if body {
		q = `SELECT ` + aiChatCols + ` FROM ai_chat`
	}
	var args []any
	var where []string
	for _, w := range strings.Fields(query) {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w)
		where = append(where, `(title LIKE ? ESCAPE '\' OR hosts LIKE ? ESCAPE '\' OR scope_label LIKE ? ESCAPE '\' OR search LIKE ? ESCAPE '\')`)
		args = append(args, "%"+esc+"%", "%"+esc+"%", "%"+esc+"%", "%"+esc+"%")
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY updated_at DESC, rowid DESC LIMIT ?`
	if limit <= 0 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIChat
	for rows.Next() {
		c, err := scanAIChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteAIChat removes one conversation.
func (s *Store) DeleteAIChat(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ai_chat WHERE id = ?`, id)
	return err
}

// ClearAIChats removes every conversation.
func (s *Store) ClearAIChats(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ai_chat`)
	return err
}

// SaveAIChatImage keeps a picture of a conversation (written once: the id is the hash of data). The conversation must
// have been saved first; deleting it deletes its pictures.
func (s *Store) SaveAIChatImage(ctx context.Context, chatID, id, mime string, data []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ai_chat_image(chat_id, id, mime, data) VALUES(?,?,?,?)`, chatID, id, mime, data)
	return err
}

// AIChatImage is a stored picture of a conversation.
type AIChatImage struct {
	MIME string
	Data []byte
}

// AIChatImages returns the pictures of a conversation by id.
func (s *Store) AIChatImages(ctx context.Context, chatID string) (map[string]AIChatImage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, mime, data FROM ai_chat_image WHERE chat_id = ?`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AIChatImage{}
	for rows.Next() {
		var id string
		var im AIChatImage
		if err := rows.Scan(&id, &im.MIME, &im.Data); err != nil {
			return nil, err
		}
		out[id] = im
	}
	return out, rows.Err()
}
