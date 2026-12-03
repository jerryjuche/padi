package connectors

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound means the chat has no stored connector with that slug.
var ErrNotFound = errors.New("connectors: not found")

// Connector is one stored credential set. Token fields hold sealed bytes; they
// are never logged or rendered.
type Connector struct {
	ID          uuid.UUID
	ChatID      int64
	Slug        string
	DisplayName string
	MCPURL      string
	AuthType    string
	Scopes      string
	Access      []byte
	Refresh     []byte
	ExpiresAt   *time.Time
	Enabled     bool
	UpdatedAt   time.Time
}

// Store is the agent.connectors repository.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore opens a dedicated pool. The gateway reuses its DSN but keeps this
// pool separate so connector traffic cannot starve task writes.
func NewStore(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		return nil, errors.New("connectors: empty DSN")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connectors: pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connectors: ping: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

const connectorColumns = `id, chat_id, slug, display_name, mcp_url, auth_type, scopes,
	enc_access_token, enc_refresh_token, expires_at, enabled, updated_at`

// Upsert inserts or replaces one chat's connector.
func (s *Store) Upsert(ctx context.Context, c Connector) error {
	if s == nil || s.pool == nil {
		return errors.New("connectors: store is not configured")
	}
	_, err := s.pool.Exec(ctx, `
		insert into agent.connectors
			(chat_id, slug, display_name, mcp_url, auth_type, scopes,
			 enc_access_token, enc_refresh_token, expires_at, enabled, updated_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,true,now())
		on conflict (chat_id, slug) do update set
			display_name=excluded.display_name,
			mcp_url=excluded.mcp_url,
			auth_type=excluded.auth_type,
			scopes=excluded.scopes,
			enc_access_token=excluded.enc_access_token,
			enc_refresh_token=excluded.enc_refresh_token,
			expires_at=excluded.expires_at,
			enabled=true,
			updated_at=now()`,
		c.ChatID, c.Slug, c.DisplayName, c.MCPURL, c.AuthType, c.Scopes,
		c.Access, c.Refresh, c.ExpiresAt)
	if err != nil {
		return fmt.Errorf("connectors: upsert %s: %w", c.Slug, err)
	}
	return nil
}

// SetTokens replaces only the sealed tokens and expiry.
func (s *Store) SetTokens(ctx context.Context, chatID int64, slug string, access, refresh []byte, expires *time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("connectors: store is not configured")
	}
	tag, err := s.pool.Exec(ctx, `
		update agent.connectors
		set enc_access_token=$3, enc_refresh_token=$4, expires_at=$5, updated_at=now()
		where chat_id=$1 and slug=$2`, chatID, slug, access, refresh, expires)
	if err != nil {
		return fmt.Errorf("connectors: tokens %s: %w", slug, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Get returns one connector.
func (s *Store) Get(ctx context.Context, chatID int64, slug string) (Connector, error) {
	if s == nil || s.pool == nil {
		return Connector{}, errors.New("connectors: store is not configured")
	}
	row := s.pool.QueryRow(ctx,
		`select `+connectorColumns+` from agent.connectors where chat_id=$1 and slug=$2 and enabled`,
		chatID, slug)
	c, err := scanConnector(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	return c, err
}

// List returns every enabled connector for a chat, oldest first.
func (s *Store) List(ctx context.Context, chatID int64) ([]Connector, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("connectors: store is not configured")
	}
	rows, err := s.pool.Query(ctx,
		`select `+connectorColumns+` from agent.connectors
		 where chat_id=$1 and enabled order by created_at`, chatID)
	if err != nil {
		return nil, fmt.Errorf("connectors: list: %w", err)
	}
	defer rows.Close()
	out := []Connector{}
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Delete removes one connector. Deleting a missing row is not an error, so a
// double tap on Disconnect stays harmless.
func (s *Store) Delete(ctx context.Context, chatID int64, slug string) error {
	if s == nil || s.pool == nil {
		return errors.New("connectors: store is not configured")
	}
	_, err := s.pool.Exec(ctx,
		`delete from agent.connectors where chat_id=$1 and slug=$2`, chatID, slug)
	if err != nil {
		return fmt.Errorf("connectors: delete %s: %w", slug, err)
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanConnector(row scanner) (Connector, error) {
	var c Connector
	err := row.Scan(&c.ID, &c.ChatID, &c.Slug, &c.DisplayName, &c.MCPURL, &c.AuthType,
		&c.Scopes, &c.Access, &c.Refresh, &c.ExpiresAt, &c.Enabled, &c.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Connector{}, err
		}
		return Connector{}, fmt.Errorf("connectors: scan: %w", err)
	}
	return c, nil
}
