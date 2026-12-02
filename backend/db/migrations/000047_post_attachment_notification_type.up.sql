-- The system notification of a post attachment the malware scan found infected (FR-8.7;
-- slice 27, chunk 27.1b). A migration of its own, as 000044: PostgreSQL cannot use a new enum
-- value in the transaction that adds it, and 000048 uses it.
ALTER TYPE notification_type ADD VALUE 'post_attachment_blocked';
