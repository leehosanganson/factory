# Dated notes and reminders

Saved note lines carrying `@YYYY-MM-DD` dates appear in the weekly digest (**This week**) and can trigger phone reminders.

## Date marker syntax

Add `@YYYY-MM-DD`, optionally followed by one space and a 24-hour `HH:MM` time (`00:00`–`23:59`), to any saved page line:

```markdown
- [ ] Pay deposit @2026-12-18
- [ ] Call the lender @2026-12-18 14:30
```

- The marker must start the line or follow a character other than a letter, digit, `_`, or `@` (so `ana@2026-12-18.example` is ignored).
- The date must be a valid calendar date in ISO format (`@2026-02-30` and `@18/12/2026` are ignored).
- Invalid times (`25:00`, `9:05`, two spaces) leave the date active and keep the trailing text intact.
- Lines inside fenced code blocks and completed tasks (`- [x]` or `- [X]`) are ignored.
- Displayed text strips list prefixes and the marker (including its time) and truncates at 120 characters.

## Weekly digest rules

| Rule | Value |
| --- | --- |
| Access | Signed-in dashboard users see only notebooks they can open; submitter API tokens omit dated lines |
| Lines per notebook | Up to 200 |
| Notebooks queried per digest | Up to 20 ready notebooks the reader can open |
| Total lines returned | Up to 50, sorted by date, then time. Lines without a time come first on their date |
| Included dates | Dates in the viewed week, plus earlier dates as overdue on the current week |
| Query budget | 3 seconds across all notebooks in parallel; slow notebooks are omitted without blocking |
| Queue sharing | Concurrent digest readers share in-flight calls; digests use at most half the Worker queue (32 of 64 slots) |

Live page edits appear in the digest once saved (on page leave, or after 60 seconds idle).

## Phone reminders

When an operator configures a phone alert URL (see [phone reminders](../guides/phone.md#phone-reminders-for-dated-notes)), Factory sends one reminder per dated line on its date:

- Lines with a time fire at that time; lines without a time fire at `08:00`.
- Dates and times use the time zone of the browser that saved the alert URL (falling back to UTC if the time zone is unknown).
