-- An agent that changes selected text works without a ticket. Only the person who asked can read such a copy.
ALTER TABLE factory_note_snapshots ALTER COLUMN thread_id DROP NOT NULL;
ALTER TABLE factory_removed_note_copies ALTER COLUMN thread_id DROP NOT NULL;
