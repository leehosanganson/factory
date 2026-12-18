// tableCsv writes a rendered table as CSV for Excel and Google Sheets: the header row first, then the body rows, each
// row padded to the widest row. Each cell is its visible text, so a link keeps its link text. The file follows
// RFC 4180 (CRLF line ends, a field with a comma, quote, CR or LF in quotes, inner quotes doubled) and starts with
// a UTF-8 byte order mark, so Excel reads accented letters correctly.
export function tableCsv(table: HTMLTableElement): string {
  const rows = Array.from(table.rows, (row) => Array.from(row.cells, (cell) => cell.textContent ?? ''));
  const width = Math.max(0, ...rows.map((row) => row.length));
  const lines = rows.map((row) => Array.from({ length: width }, (_, column) => csvField(row[column] ?? '')).join(','));
  return `\uFEFF${lines.map((line) => `${line}\r\n`).join('')}`;
}

// A plain number such as -12 or -3.5 stays a number. Any other cell that starts with =, +, -, @, tab or CR gets a
// leading ' so a spreadsheet shows it as text and never runs it as a formula (OWASP CSV injection guidance).
const plainNumber = /^[-+]?\d+(?:\.\d+)?$/;
const formulaStart = /^[=+\-@\t\r]/;

function csvField(text: string): string {
  const safe = formulaStart.test(text) && !plainNumber.test(text) ? `'${text}` : text;
  return /[",\r\n]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe;
}
