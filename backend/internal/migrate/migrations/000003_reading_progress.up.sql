-- Reading progress per user and book (book_id is the storage object key).
CREATE TABLE IF NOT EXISTS public.reading_progress (
    user_id INTEGER NOT NULL,
    book_id TEXT NOT NULL CHECK (char_length(book_id) BETWEEN 1 AND 255),
    progress INTEGER NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
    location TEXT NOT NULL DEFAULT '' CHECK (char_length(location) <= 1024),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, book_id),
    CONSTRAINT reading_progress_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE
);
