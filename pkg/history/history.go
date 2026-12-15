package history

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type HistoryStore struct {
	db *sql.DB
}

func New(dbPath string) (*HistoryStore, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open history db: %w", err)
	}

	// Enable WAL mode, busy timeout, and foreign keys for concurrent safety
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to configure sqlite pragmas: %w", err)
	}
	db.SetMaxOpenConns(1)

	// Create tables if not exists
	query := `
	CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id TEXT UNIQUE,
		chat_jid TEXT,
		sender_jid TEXT,
		content TEXT,
		timestamp DATETIME,
		is_from_me BOOLEAN
	);
	CREATE INDEX IF NOT EXISTS idx_chat_jid ON messages(chat_jid);
	CREATE INDEX IF NOT EXISTS idx_timestamp ON messages(timestamp);

	CREATE TABLE IF NOT EXISTS media (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id TEXT UNIQUE,
		chat_jid TEXT,
		sender_jid TEXT,
		media_type TEXT,
		mimetype TEXT,
		filename TEXT,
		timestamp DATETIME,
		extra_data_json TEXT
	);
	CREATE INDEX IF NOT EXISTS idx_media_chat_jid ON media(chat_jid);
	`
	_, err = db.Exec(query)
	if err != nil {
		return nil, fmt.Errorf("failed to create tables: %w", err)
	}

	return &HistoryStore{db: db}, nil
}

// Close cleanly closes the underlying SQLite database.
func (h *HistoryStore) Close() error {
	if h == nil || h.db == nil {
		return nil
	}
	return h.db.Close()
}

func (h *HistoryStore) SaveMessage(messageID, chatJID, senderJID, content string, timestamp time.Time, isFromMe bool) error {
	query := `INSERT OR IGNORE INTO messages (message_id, chat_jid, sender_jid, content, timestamp, is_from_me) VALUES (?, ?, ?, ?, ?, ?)`
	_, err := h.db.Exec(query, messageID, chatJID, senderJID, content, timestamp, isFromMe)
	if err != nil {
		return fmt.Errorf("failed to save message: %w", err)
	}
	return nil
}

// MediaInfo represents metadata for a stored media file
type MediaInfo struct {
	ID            int64
	MessageID     string
	ChatJID       string
	SenderJID     string
	MediaType     string
	MimeType      string
	Filename      string
	Timestamp     time.Time
	ExtraDataJSON string
}

func (h *HistoryStore) SaveMedia(info MediaInfo) (int64, error) {
	query := `INSERT INTO media (message_id, chat_jid, sender_jid, media_type, mimetype, filename, timestamp, extra_data_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	res, err := h.db.Exec(query, info.MessageID, info.ChatJID, info.SenderJID, info.MediaType, info.MimeType, info.Filename, info.Timestamp, info.ExtraDataJSON)
	if err != nil {
		return 0, fmt.Errorf("failed to save media: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("failed to get last insert id: %w", err)
	}
	return id, nil
}

func (h *HistoryStore) GetMedia(id int64) (*MediaInfo, error) {
	query := `SELECT id, message_id, chat_jid, sender_jid, media_type, mimetype, filename, timestamp, extra_data_json FROM media WHERE id = ?`
	row := h.db.QueryRow(query, id)

	var info MediaInfo
	err := row.Scan(&info.ID, &info.MessageID, &info.ChatJID, &info.SenderJID, &info.MediaType, &info.MimeType, &info.Filename, &info.Timestamp, &info.ExtraDataJSON)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get media: %w", err)
	}
	return &info, nil
}

func (h *HistoryStore) GetRecentMessages(chatJID string, limit int) ([]string, error) {
	query := `
	SELECT sender_jid, content, timestamp, is_from_me 
	FROM messages 
	WHERE chat_jid = ? 
	ORDER BY timestamp DESC 
	LIMIT ?`

	rows, err := h.db.Query(query, chatJID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query recent messages: %w", err)
	}
	defer rows.Close()

	var messages []string
	var rawMessages []string
	for rows.Next() {
		var senderJID, content string
		var timestamp time.Time
		var isFromMe bool
		if err := rows.Scan(&senderJID, &content, &timestamp, &isFromMe); err != nil {
			return nil, err
		}

		prefix := "User"
		if isFromMe {
			prefix = "Me"
		} else {
			prefix = "User"
		}

		// Format: "[2023-01-01 12:00:00] User: Message"
		formatted := fmt.Sprintf("[%s] %s: %s", timestamp.Format("2006-01-02 15:04:05"), prefix, content)
		rawMessages = append(rawMessages, formatted)
	}

	// Reverse to get chronological order (Oldest -> Newest)
	for i := len(rawMessages) - 1; i >= 0; i-- {
		messages = append(messages, rawMessages[i])
	}

	return messages, nil
}

// GetMessagesSince returns messages after the given unix timestamp
// Returns formatted messages list, the timestamp of the last message (maxUnix), and error
func (h *HistoryStore) GetMessagesSince(chatJID string, sinceUnix int64) ([]string, int64, error) {
	// If sinceUnix is 0, getting ALL messages might be too much, maybe default to last 10?
	// But the user request implies grabbing "new" messages.
	// If it's a new task, maybe start fresh?
	// Let's assume if 0 (never processed), we get recent ones to kickstart, OR we get all since 0.
	// User said: "When the task starts it may encounter no new messages... and that's ok"
	// But for the very FIRST run, we want the prompt/trigger message.
	// The trigger message is already saved.
	// If we return nothing for timestamp 0, the task sees nothing.
	// Strategy: If sinceUnix is 0, we treat it as "GetRecent(10)" to establish context,
	// and set timestamp to the latest.

	if sinceUnix == 0 {
		// Just reuse GetRecentMessages but we need the max timestamp too
		// Implementing a variation here
		query := `
		SELECT sender_jid, content, timestamp, is_from_me 
		FROM messages 
		WHERE chat_jid = ? 
		ORDER BY timestamp DESC 
		LIMIT 10`

		rows, err := h.db.Query(query, chatJID)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to query initial messages: %w", err)
		}
		defer rows.Close()

		var rawMessages []string
		var maxUnix int64 = 0

		for rows.Next() {
			var sender string
			var content string
			var ts time.Time
			var isFromMe bool
			if err := rows.Scan(&sender, &content, &ts, &isFromMe); err != nil {
				return nil, 0, err
			}

			if ts.Unix() > maxUnix {
				maxUnix = ts.Unix()
			}

			prefix := "User"
			if isFromMe {
				prefix = "Me"
			}

			formatted := fmt.Sprintf("[%s] %s: %s", ts.Format("2006-01-02 15:04:05"), prefix, content)
			rawMessages = append(rawMessages, formatted)
		}

		// Reverse
		var messages []string
		for i := len(rawMessages) - 1; i >= 0; i-- {
			messages = append(messages, rawMessages[i])
		}
		return messages, maxUnix, nil
	}

	// Normal case: Get messages strictly > sinceUnix
	query := `
	SELECT sender_jid, content, timestamp, is_from_me 
	FROM messages 
	WHERE chat_jid = ? AND timestamp > ?
	ORDER BY timestamp ASC`

	sinceTime := time.Unix(sinceUnix, 0)
	rows, err := h.db.Query(query, chatJID, sinceTime)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query new messages: %w", err)
	}
	defer rows.Close()

	var messages []string
	var maxUnix int64 = sinceUnix

	for rows.Next() {
		var sender string
		var content string
		var ts time.Time
		var isFromMe bool
		if err := rows.Scan(&sender, &content, &ts, &isFromMe); err != nil {
			return nil, 0, err
		}

		if ts.Unix() > maxUnix {
			maxUnix = ts.Unix()
		}

		prefix := "User"
		if isFromMe {
			prefix = "Me"
		}

		formatted := fmt.Sprintf("[%s] %s: %s", ts.Format("2006-01-02 15:04:05"), prefix, content)
		messages = append(messages, formatted)
	}

	return messages, maxUnix, nil
}

// HistoryStats summarizes overall database counts for inspection.
type HistoryStats struct {
	TotalMessages   int        `json:"total_messages"`
	TotalChats      int        `json:"total_chats"`
	TotalMedia      int        `json:"total_media"`
	NewestMessageAt *time.Time `json:"newest_message_at,omitempty"`
}

// ChatSummary summarizes a distinct chat in history.db.
type ChatSummary struct {
	ChatJID       string    `json:"chat_jid"`
	MessageCount  int       `json:"message_count"`
	MediaCount    int       `json:"media_count"`
	LastMessageAt time.Time `json:"last_message_at"`
	LastSenderJID string    `json:"last_sender_jid"`
	LastIsFromMe  bool      `json:"last_is_from_me"`
	LastContent   string    `json:"last_content"`
}

// MessageRecord is a structured row from the messages table.
type MessageRecord struct {
	ID        int64     `json:"id"`
	MessageID string    `json:"message_id"`
	ChatJID   string    `json:"chat_jid"`
	SenderJID string    `json:"sender_jid"`
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
	IsFromMe  bool      `json:"is_from_me"`
}

func parseSQLiteTime(val any) time.Time {
	switch v := val.(type) {
	case time.Time:
		return v
	case []byte:
		return parseSQLiteTimeString(string(v))
	case string:
		return parseSQLiteTimeString(v)
	case int64:
		return time.Unix(v, 0)
	default:
		return time.Time{}
	}
}

func parseSQLiteTimeString(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// GetStats returns aggregate message, chat, and media counts.
func (h *HistoryStore) GetStats() (HistoryStats, error) {
	var stats HistoryStats
	if err := h.db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT chat_jid) FROM messages`).Scan(&stats.TotalMessages, &stats.TotalChats); err != nil {
		return stats, fmt.Errorf("failed to query message stats: %w", err)
	}
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM media`).Scan(&stats.TotalMedia); err != nil {
		return stats, fmt.Errorf("failed to query media stats: %w", err)
	}
	var newestRaw any
	err := h.db.QueryRow(`SELECT timestamp FROM messages ORDER BY timestamp DESC LIMIT 1`).Scan(&newestRaw)
	if err == nil && newestRaw != nil {
		t := parseSQLiteTime(newestRaw)
		if !t.IsZero() {
			stats.NewestMessageAt = &t
		}
	} else if err != nil && err != sql.ErrNoRows {
		return stats, fmt.Errorf("failed to query newest message timestamp: %w", err)
	}
	return stats, nil
}

// ListChats returns distinct chats ordered by most recent message timestamp descending.
func (h *HistoryStore) ListChats(search string, limit int) ([]ChatSummary, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	args := []any{}
	whereClause := ""
	if strings.TrimSpace(search) != "" {
		whereClause = "WHERE m.chat_jid LIKE ?"
		args = append(args, "%"+strings.TrimSpace(search)+"%")
	}
	args = append(args, limit)

	query := fmt.Sprintf(`
	WITH chat_agg AS (
		SELECT chat_jid, COUNT(*) AS msg_count, MAX(id) AS last_id
		FROM messages
		GROUP BY chat_jid
	),
	media_agg AS (
		SELECT chat_jid, COUNT(*) AS media_count
		FROM media
		GROUP BY chat_jid
	)
	SELECT
		c.chat_jid,
		c.msg_count,
		COALESCE(ma.media_count, 0),
		m.timestamp,
		m.sender_jid,
		m.is_from_me,
		m.content
	FROM chat_agg c
	JOIN messages m ON m.id = c.last_id
	LEFT JOIN media_agg ma ON ma.chat_jid = c.chat_jid
	%s
	ORDER BY m.timestamp DESC, m.id DESC
	LIMIT ?`, whereClause)

	rows, err := h.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list chats: %w", err)
	}
	defer rows.Close()

	chats := make([]ChatSummary, 0)
	for rows.Next() {
		var cs ChatSummary
		var tsRaw any
		if err := rows.Scan(&cs.ChatJID, &cs.MessageCount, &cs.MediaCount, &tsRaw, &cs.LastSenderJID, &cs.LastIsFromMe, &cs.LastContent); err != nil {
			return nil, fmt.Errorf("failed to scan chat summary: %w", err)
		}
		cs.LastMessageAt = parseSQLiteTime(tsRaw)
		chats = append(chats, cs)
	}
	return chats, rows.Err()
}

// GetChatMessages returns structured messages for a chat in chronological order (oldest -> newest).
func (h *HistoryStore) GetChatMessages(chatJID string, limit int, beforeID int64, search string) ([]MessageRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	var conds []string
	var args []any
	conds = append(conds, "chat_jid = ?")
	args = append(args, chatJID)

	if beforeID > 0 {
		conds = append(conds, "id < ?")
		args = append(args, beforeID)
	}
	if strings.TrimSpace(search) != "" {
		conds = append(conds, "content LIKE ?")
		args = append(args, "%"+strings.TrimSpace(search)+"%")
	}
	args = append(args, limit)

	query := fmt.Sprintf(`
	SELECT id, message_id, chat_jid, sender_jid, content, timestamp, is_from_me
	FROM messages
	WHERE %s
	ORDER BY timestamp DESC, id DESC
	LIMIT ?`, strings.Join(conds, " AND "))

	rows, err := h.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query chat messages: %w", err)
	}
	defer rows.Close()

	raw := make([]MessageRecord, 0)
	for rows.Next() {
		var rec MessageRecord
		var tsRaw any
		if err := rows.Scan(&rec.ID, &rec.MessageID, &rec.ChatJID, &rec.SenderJID, &rec.Content, &tsRaw, &rec.IsFromMe); err != nil {
			return nil, fmt.Errorf("failed to scan message: %w", err)
		}
		rec.Timestamp = parseSQLiteTime(tsRaw)
		raw = append(raw, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Reverse to chronological order (oldest -> newest)
	for i, j := 0, len(raw)-1; i < j; i, j = i+1, j-1 {
		raw[i], raw[j] = raw[j], raw[i]
	}
	return raw, nil
}

// ListMedia returns stored media metadata ordered by ID descending.
func (h *HistoryStore) ListMedia(chatJID string, mediaType string, limit int) ([]MediaInfo, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	var conds []string
	var args []any
	if strings.TrimSpace(chatJID) != "" {
		conds = append(conds, "chat_jid = ?")
		args = append(args, strings.TrimSpace(chatJID))
	}
	if strings.TrimSpace(mediaType) != "" {
		conds = append(conds, "media_type = ?")
		args = append(args, strings.TrimSpace(mediaType))
	}
	args = append(args, limit)

	whereClause := ""
	if len(conds) > 0 {
		whereClause = "WHERE " + strings.Join(conds, " AND ")
	}

	query := fmt.Sprintf(`
	SELECT id, message_id, chat_jid, sender_jid, media_type, mimetype, filename, timestamp, extra_data_json
	FROM media
	%s
	ORDER BY id DESC
	LIMIT ?`, whereClause)

	rows, err := h.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list media: %w", err)
	}
	defer rows.Close()

	items := make([]MediaInfo, 0)
	for rows.Next() {
		var info MediaInfo
		var tsRaw any
		if err := rows.Scan(&info.ID, &info.MessageID, &info.ChatJID, &info.SenderJID, &info.MediaType, &info.MimeType, &info.Filename, &tsRaw, &info.ExtraDataJSON); err != nil {
			return nil, fmt.Errorf("failed to scan media info: %w", err)
		}
		info.Timestamp = parseSQLiteTime(tsRaw)
		items = append(items, info)
	}
	return items, rows.Err()
}
