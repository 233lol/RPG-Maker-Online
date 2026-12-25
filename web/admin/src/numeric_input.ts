// Parse an Element Plus numeric input value. Clearing an el-input-number emits
// null/undefined (or an empty string); callers must treat that as "missing"
// instead of coercing it to 0, which has real meaning (unlimited).
export function numberInputValue(value: unknown): number | null {
  if (typeof value === "number") return Number.isFinite(value) ? value : null;
  if (typeof value === "string") {
    const trimmed = value.trim();
    if (!trimmed) return null;
    const parsed = Number(trimmed);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}
