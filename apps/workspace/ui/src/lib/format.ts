import type { Field, Value } from "@/lib/api"

const money = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 0 })
const number = new Intl.NumberFormat("en-US", { maximumFractionDigits: 1 })
const date = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", timeZone: "UTC" })

export const isNumber = (kind: Field["kind"]) => kind === "money" || kind === "number"

export function format(value: Value, kind: Field["kind"]): string {
  if (kind === "money") return money.format(Number(value))
  if (kind === "number") return number.format(Number(value))
  if (kind === "date") return date.format(new Date(value))
  return String(value)
}

const relative = new Intl.RelativeTimeFormat("en-US", { numeric: "auto" })

// daysFromToday counts from the user's own date. Dates have no time, so both count as midnight UTC.
export function daysFromToday(date: Value): number {
  const now = new Date()
  return Math.round((Date.parse(String(date)) - Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())) / 86_400_000)
}

// relativeDay is "today", "tomorrow", "in 12 days" or "3 days ago".
export function relativeDay(date: Value): string {
  const days = daysFromToday(date)
  return Number.isNaN(days) ? "" : relative.format(days, "day")
}
