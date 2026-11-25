/** Lowercases and strips combining marks ("Über" → "uber"); must match db.Fold on the server. */
export function fold(s: string): string {
  return s.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();
}
