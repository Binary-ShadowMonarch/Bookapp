BEGIN;

ALTER TABLE public.refresh_tokens DROP COLUMN IF EXISTS used_at;
COMMENT ON COLUMN public.refresh_tokens.token IS NULL;

ALTER TABLE public.email_verifications DROP COLUMN IF EXISTS attempts;

COMMIT;