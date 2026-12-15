// Mirrors internal/pairing/phone.go, so the form shows the number the server will use.
export function normalizePhone(input: string): string | null {
  let s = input.trim();
  const plus = s.startsWith("+");
  if (plus) s = s.slice(1);
  if (/[^\d\s\-.() ]/.test(s)) return null;
  let d = s.replace(/\D/g, "");
  if (!plus) {
    if (d.startsWith("00")) d = d.slice(2);
    else if (d.startsWith("0")) d = `62${d.slice(1)}`;
    else if (d.startsWith("8")) d = `62${d}`;
  }
  if (d.length < 8 || d.length > 15 || d.startsWith("0")) return null;
  return d;
}
