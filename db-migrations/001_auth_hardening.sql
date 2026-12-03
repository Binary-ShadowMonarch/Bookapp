BEGIN;
ALTER TABLE public.refresh_tokens ADD COLUMN IF NOT EXISTS used_at TIMESTAMPTZ;
COMMENT ON COLUMN public.refresh_tokens.token IS 'SHA-256 hex digest of the refresh JWT, never the raw token';
ALTER TABLE public.email_verifications ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0;
COMMIT;
