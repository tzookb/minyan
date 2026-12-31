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
