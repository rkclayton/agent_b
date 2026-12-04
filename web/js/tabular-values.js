export function delimitedRows(rows, delimiter) {
  const cell = value => delimiter === "," || /[\t\r\n"]/.test(value)
    ? `"${value.replaceAll('"', '""')}"` : value;
  return rows.map(row => row.map(cell).join(delimiter)).join("\r\n") + "\r\n";
}

export async function copyTableText(document, value, status) {
  try {
    await document.defaultView.navigator.clipboard.writeText(value);
    status.textContent = "Copied";
  } catch { status.textContent = "Copy failed"; }
}
