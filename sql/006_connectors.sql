-- M5: encrypted connector vault. Forward-only and idempotent.
-- Apply with: psql "$DATABASE_URL" -f sql/006_connectors.sql
--
-- Only agent_gateway may read this table. Tokens are AES-256-GCM sealed by the
-- gateway before insert, so a database dump alone cannot use them.

create table if not exists agent.connectors (
  id                uuid primary key default gen_random_uuid(),
  chat_id           bigint not null,
  slug              text not null,
  display_name      text not null default '',
  mcp_url           text not null default '',
  auth_type         text not null default 'oauth2_pkce',
  scopes            text not null default '',
  enc_access_token  bytea,
  enc_refresh_token bytea,
  expires_at        timestamptz,
  enabled           boolean not null default true,
  created_at        timestamptz not null default now(),
  updated_at        timestamptz not null default now(),
  unique (chat_id, slug)
);

do $$
begin
  if not exists (
    select 1 from pg_constraint where conname = 'connectors_auth_type_check'
  ) then
    alter table agent.connectors
      add constraint connectors_auth_type_check
      check (auth_type in ('device_flow', 'oauth2_pkce', 'bearer_token'));
  end if;
end
$$;

create index if not exists connectors_chat_idx on agent.connectors (chat_id, enabled);

alter table agent.connectors enable row level security;

-- RLS with zero policies denies anon and authenticated. Revoke the grants too,
-- so the Supabase REST surface cannot even describe the table.
do $$
begin
  if exists (select 1 from pg_roles where rolname = 'anon') then
    execute 'revoke all on agent.connectors from anon, authenticated';
  end if;
end
$$;

grant usage on schema agent to agent_gateway;
grant select, insert, update, delete on agent.connectors to agent_gateway;
