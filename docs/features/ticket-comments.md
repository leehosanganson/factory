# Ticket comments

Open **Request review** to read or add to a ticket's discussion. Each ticket (Thread) has one timeline. It shows the request, comments, questions, agent replies and Job status events, oldest first. Earlier answers stay in the discussion. A comment that started a Job appears once, not again as a request.

## Sending a comment

Use the box below the timeline. Press Ctrl+Enter or Command+Enter to send. The browser keeps unsent text for the ticket in this tab, including across a reload when session storage is available. It clears the draft after a successful send. An open review refreshes with the request, normally every five seconds.

- **Answer** sends the submitter's answer to an open agent question as the next Job.
- **Send back** starts a follow-up Job on the ticket's project when the submitter comments on an idle, open request with previous work. The comment becomes the task.
- **Comment** records a note without starting work. This applies to teammates, completed tickets and tickets with no agent and no run. While work is queued or running, the submitter's note is marked `next_run`. It does not interrupt the Job or send instructions to the running agent. Use **Stop** to stop or redirect work.

The submitter, assigned owner and teammates with project access can read and comment. Assignment alone does not let another person start a Job with a comment. Teammates see the questions, answers, follow-ups and replies, plus the read-only pull request link, **What changed** and **How it was checked**. They do not see the original specification. Write comments and replies for this shared audience.

## API

`GET /v1/threads/{id}/entries` returns `entries`, `has_more` and `next_cursor`. Pass the returned cursor as `after` for the next page. `limit` defaults to 50 and cannot exceed 100. This is a live view: refresh from the beginning if an event used as a cursor is no longer present.

`POST /v1/threads/{id}/comments` takes JSON such as `{"body":"Please keep both versions."}`. Supply a unique `Idempotency-Key` for each comment. Retry the same body with the same key to get the retained entry, including its `started_job_id` if it started a Job. Reusing the key on the same ticket as the same person with different text returns 409. Browser writes also require a same-origin session and CSRF token.

The body must contain 1 to 4,000 Unicode characters after cleaning. Factory strips control characters other than tabs and line feeds and trims surrounding whitespace. Job task limits also apply if the comment starts work. The only input field is `body`. The controller limits comment submissions to 20 per person per minute and returns 429 when the limit is reached.

SQLite and PostgreSQL keep comments with their Thread. The in-memory controller retains the latest comments up to its record limit. The existing `POST /v1/threads/{id}/jobs` endpoint still adds a Job directly.
