import * as React from "react"
import { createLibrary, defineComponent, action, tagSchemaId, useIsStreaming, useRendererQuery, useTriggerAction } from "@openuidev/react-lang"
import { CheckIcon, LightbulbIcon } from "lucide-react"
import { Bar, BarChart, LabelList, XAxis, YAxis } from "recharts"
import { cn } from "cn"
import { z } from "zod/v4"

import { Badge } from "@/components/ui/badge"
import { Button as UIButton } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart"
import { Skeleton } from "@/components/ui/skeleton"
import { Table as UITable, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import type { Field, Records, Row, Value } from "@/lib/api"
import { format, isNumber } from "@/lib/format"
import { Page, useProblem } from "@/lib/page"

// The components that the model can use, and all it knows about them: the names, props and
// descriptions here become its instructions (prompt.mjs, run by npm run build). To add one, define it
// and list it in the library at the end. Nothing else has to change, on the server either.

const kinds = ["text", "status", "date", "number", "money"] as const
const records = z.object({
  fields: z.array(z.object({ name: z.string(), label: z.string(), kind: z.enum(kinds) })),
  rows: z.array(z.any()),
})
tagSchemaId(records, "Records")

const Metric = defineComponent({
  name: "Metric",
  description: "One key figure. Work it out from a Query, such as @Sum(deals.rows.price) or @Count(tasks.rows)",
  props: z.object({ label: z.string(), value: z.number(), kind: z.enum(["number", "money"]).optional() }),
  component: function Metric({ props }) {
    const ready = useReady()
    return (
      <Card className="gap-1">
        <CardHeader>
          <CardDescription>{props.label}</CardDescription>
          <CardTitle className="text-2xl font-semibold tracking-tight tabular-nums">
            {ready ? format(props.value, props.kind ?? "number") : <Skeleton className="my-1 h-6 w-20" />}
          </CardTitle>
        </CardHeader>
      </Card>
    )
  },
})

const Metrics = defineComponent({
  name: "Metrics",
  description: "Two to four key figures in a row",
  props: z.object({ items: z.array(Metric.ref) }),
  component: ({ props, renderNode }) => (
    <div className="grid grid-cols-[repeat(auto-fit,minmax(9.5rem,1fr))] gap-3">{renderNode(props.items)}</div>
  ),
})

const Table = defineComponent({
  name: "Table",
  description: "Records in rows. columns are names of fields",
  props: z.object({ data: records, columns: z.array(z.string()), title: z.string().optional() }),
  component: function Table({ props: { data, columns: names, title } }) {
    const columns = useFields("Table", data, names)
    if (!columns || data.rows.length === 0) return <Nothing title={title} loading={!columns} />
    return (
      <Card className="gap-2 py-0">
        {title && (
          <CardHeader className="pt-4">
            <CardTitle>{title}</CardTitle>
          </CardHeader>
        )}
        <UITable>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              {columns.map((c) => (
                <TableHead key={c.name} className={cn("text-muted-foreground first:pl-4 last:pr-4", isNumber(c.kind) && "text-right")}>
                  {c.label}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {data.rows.map((r: Row) => (
              <Record key={r.id} row={r} columns={columns} />
            ))}
          </TableBody>
        </UITable>
      </Card>
    )
  },
})

function Record({ row, columns }: { row: Row; columns: Field[] }) {
  return (
    <TableRow className={useChanged(row, columns)}>
      {columns.map((c, i) => (
        <TableCell
          key={c.name}
          className={cn(
            "py-3 first:pl-4 last:pr-4",
            i === 0 && "font-medium",
            isNumber(c.kind) && "text-right tabular-nums",
            c.kind === "text" && "min-w-32 whitespace-normal"
          )}
        >
          <Cell value={row[c.name]} kind={c.kind} />
        </TableCell>
      ))}
    </TableRow>
  )
}

function Cell({ value, kind }: { value: Value; kind: Field["kind"] }) {
  if (kind !== "status") return format(value, kind)
  const done = value === "Done"
  return (
    <Badge variant={done ? "secondary" : "outline"}>
      {done && <CheckIcon data-icon="inline-start" />}
      {value}
    </Badge>
  )
}

const Board = defineComponent({
  name: "Board",
  description: "Cards in a column for each value of a field, such as a pipeline by stage. The first of columns is the title of a card",
  props: z.object({ data: records, groupBy: z.string(), columns: z.array(z.string()), title: z.string().optional() }),
  component: function Board({ props: { data, groupBy, columns: names, title } }) {
    const fields = useFields("Board", data, [groupBy, ...names])
    if (!fields || data.rows.length === 0) return <Nothing title={title} loading={!fields} />
    // The columns come in the order in which the records are.
    const groups = Map.groupBy(data.rows as Row[], (r) => String(r[groupBy]))
    return (
      <section className="grid gap-3">
        {title && <h3 className="text-base font-medium">{title}</h3>}
        <div className="grid grid-cols-[repeat(auto-fit,minmax(12rem,1fr))] gap-3">
          {[...groups].map(([name, rows]) => (
            <div key={name} className="flex flex-col gap-2 rounded-xl bg-muted p-2">
              <div className="flex items-center justify-between px-2 pt-1 text-sm font-medium">
                {name}
                <span className="text-muted-foreground tabular-nums">{rows.length}</span>
              </div>
              {rows.map((r) => (
                <BoardCard key={r.id} row={r} columns={fields.slice(1)} />
              ))}
            </div>
          ))}
        </div>
      </section>
    )
  },
})

function BoardCard({ row, columns }: { row: Row; columns: Field[] }) {
  const [title, ...rest] = columns
  return (
    <Card size="sm" className={cn("gap-1", useChanged(row, columns))}>
      <CardHeader>
        <CardTitle>{format(row[title.name], title.kind)}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-wrap justify-between gap-x-3 text-muted-foreground tabular-nums">
        {rest.map((c) => (
          <span key={c.name}>{format(row[c.name], c.kind)}</span>
        ))}
      </CardContent>
    </Card>
  )
}

const Bars = defineComponent({
  name: "Bars",
  description: "A bar for each record, to compare one number. label and value are names of fields. Sort the Query by the value",
  props: z.object({ data: records, label: z.string(), value: z.string(), title: z.string().optional() }),
  component: function Bars({ props }) {
    const fields = useFields("Bars", props.data, [props.label, props.value])
    const [label, value] = fields ?? []
    useProblem(value && !isNumber(value.kind) ? `Bars: ${value.name} is not a number` : "")
    if (!fields || props.data.rows.length === 0) return <Nothing title={props.title} loading={!fields} />
    return (
      <Card className="gap-2">
        <CardHeader>
          <CardTitle>{props.title ?? value.label}</CardTitle>
          {props.title && props.title !== value.label && <CardDescription>{value.label}</CardDescription>}
        </CardHeader>
        <CardContent>
          <ChartContainer
            config={{ [value.name]: { label: value.label, color: "var(--chart-1)" } }}
            className="aspect-auto w-full"
            style={{ height: props.data.rows.length * 38 + 8 }}
          >
            <BarChart data={props.data.rows} layout="vertical" margin={{ left: 0, right: value.kind === "money" ? 76 : 36 }}>
              <XAxis type="number" hide domain={[0, "dataMax"]} />
              <YAxis type="category" dataKey={label.name} width={144} tickLine={false} axisLine={false} tick={{ fontSize: 13, fill: "var(--muted-foreground)" }} />
              <ChartTooltip cursor={false} content={<ChartTooltipContent hideIndicator />} />
              <Bar
                dataKey={value.name}
                fill={`var(--color-${value.name})`}
                radius={6}
                barSize={20}
                isAnimationActive={!matchMedia("(prefers-reduced-motion: reduce)").matches}
                animationDuration={600}
              >
                <LabelList
                  dataKey={value.name}
                  position="right"
                  offset={8}
                  fill="var(--foreground)"
                  className="font-medium tabular-nums"
                  fontSize={13}
                  formatter={(v) => format(v as Value, value.kind)}
                />
              </Bar>
            </BarChart>
          </ChartContainer>
        </CardContent>
      </Card>
    )
  },
})

const Note = defineComponent({
  name: "Note",
  description: "One or two sentences that point out what matters. Take values in it from a Query, so that it stays true",
  props: z.object({ text: z.string() }),
  component: function Note({ props }) {
    const ready = useReady()
    return (
      <Card className="bg-primary/8 ring-primary/20">
        <CardContent className="flex gap-3 text-[0.9375rem] leading-relaxed">
          <LightbulbIcon className="mt-1 size-4 shrink-0 text-primary" aria-hidden />
          {ready ? <p>{props.text}</p> : <Skeleton className="my-1 h-4 w-2/3" />}
        </CardContent>
      </Card>
    )
  },
})

const Button = defineComponent({
  name: "Button",
  description: "A likely next step: a label of two to four words that starts with a verb, and an @ToAssistant with what the user would ask",
  props: z.object({ label: z.string(), action: action().optional() }),
  component: function Button({ props }) {
    const trigger = useTriggerAction()
    const { busy } = React.useContext(Page)
    return (
      <UIButton className="h-10 px-4 not-first:border-border not-first:bg-background not-first:text-foreground not-first:hover:bg-muted" disabled={busy} onClick={() => void trigger(props.label, undefined, props.action)}>
        {props.label}
      </UIButton>
    )
  },
})

const Actions = defineComponent({
  name: "Actions",
  description: "One to three buttons, at the end of a view",
  props: z.object({ buttons: z.array(Button.ref) }),
  component: ({ props, renderNode }) => <div className="flex flex-wrap gap-2">{renderNode(props.buttons)}</div>,
})

const View = defineComponent({
  name: "View",
  description: "The whole view: two to four components, top to bottom",
  props: z.object({ children: z.array(z.union([Metrics.ref, Table.ref, Board.ref, Bars.ref, Note.ref, Actions.ref])) }),
  component: ({ props, renderNode }) => (
    <div className="grid gap-4">
      {props.children.map(
        (child, i) =>
          child && (
            <div key={i} className="min-w-0 animate-in duration-500 fade-in slide-in-from-bottom-3 motion-reduce:animate-none">
              {renderNode(child)}
            </div>
          )
      )}
    </div>
  ),
})

export const library = createLibrary({
  root: "View",
  components: [View, Metrics, Metric, Table, Board, Bars, Note, Actions, Button],
})

// useFields finds the fields with these names, or returns null while the data is not there. A name that
// doesn't exist is reported to the model.
function useFields(component: string, data: Records | undefined, names: string[] = []): Field[] | null {
  const known = data?.fields ?? []
  const missing = known.length > 0 ? names.filter((n) => !known.some((f) => f.name === n)) : []
  useProblem(missing.length > 0 ? `${component}: no field ${missing.join(", ")}; there is ${known.map((f) => f.name).join(", ")}` : "")
  const found = names.flatMap((n) => known.find((f) => f.name === n) ?? [])
  return known.length > 0 && found.length === names.length ? found : null
}

function Nothing({ title, loading }: { title?: string; loading: boolean }) {
  if (loading) return <Skeleton className="h-32 rounded-xl" />
  return (
    <Card>
      {title && (
        <CardHeader>
          <CardTitle>{title}</CardTitle>
        </CardHeader>
      )}
      <CardContent className="text-muted-foreground">No records match.</CardContent>
    </Card>
  )
}

// useReady is false until the first data is there. Before that a figure is 0 and a text has holes, which
// would look like the truth. Queries start when the program is complete, right after it is drawn.
function useReady() {
  const writing = useIsStreaming()
  const { isLoading } = useRendererQuery()
  const [ready, setReady] = React.useState(false)
  React.useEffect(() => {
    if (writing || isLoading || ready) return
    const wait = setTimeout(() => setReady(true), 50)
    return () => clearTimeout(wait)
  }, [writing, isLoading, ready])
  return ready
}

// useChanged returns the class that lights up a record each time the values it shows change.
function useChanged(row: Row, columns: Field[]) {
  const now = JSON.stringify(columns.map((c) => row[c.name]))
  const [seen, setSeen] = React.useState({ now, times: 0 })
  if (seen.now !== now) setSeen({ now, times: seen.times + 1 })
  return seen.times === 0 ? "" : seen.times % 2 ? "changed" : "changed-again"
}
