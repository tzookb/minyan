# minyan workspace

A workspace for a real estate agent whose screens are written by the model. Ask "Show my waterfront
buyers by budget" and it writes that view while you watch, from tables, boards, timelines, comparisons,
charts and buttons.

```sh
cd apps/workspace
ANTHROPIC_API_KEY=... go run .   # then open http://127.0.0.1:8080
go run . -demo                   # no key: scripted replies to the suggested questions
```

The customers, listings and deals are made up. Records, chats and views are saved in
`~/.minyan/workspace.json`. It has no login, so it only answers this machine.

## How a view is made

The model writes a program in [OpenUI Lang](https://github.com/thesysdev/openui), a small language for
this, and the page runs it with [shadcn/ui](https://ui.shadcn.com) components:

```
root = View([list])
list = Table(buyers, ["name", "budget"], "Waterfront buyers")
buyers = Query("find_records", {source: "customers", sort_by: "budget", desc: true}, {fields: [], rows: []})
```

1. `npm run build` turns the components in `ui/src/library.tsx` into instructions for the model, in
   `dist/openui-prompt.txt`. The server adds what records there are.
2. The model calls `show_view` with a program. The page draws the layout line by line while it is written.
3. Then the page sends the queries to the server. **What is saved is the program, not the data**, so a view
   you open next week shows that week's records. Dates in it are relative, such as `today+7`.
4. The page reports what is wrong with a view, such as a field that doesn't exist. That is the result of
   the model's tool call, so it can fix it.

When a record changes, and when you come back to the page, the queries run again.

Each session is tagged with a customer or a deal. The server only lets its queries reach the records with
that tag, whatever the program asks for.

## Changing it

| To | Change |
|---|---|
| add a component | `ui/src/library.tsx`. The server doesn't know the components |
| use your own data | `database.run` and `database.update` in `data.go`, and its fields |

Ask the user before `update_record` writes to real records: see the approval plugin in
[`examples/plugin`](../../examples/plugin).

The page's source is in `ui/` and its build, which is committed, in `dist/`. After changing `ui/`:

```sh
cd apps/workspace/ui && npm install && npm run build
```

For live reload, start the app and then `npm run dev` here. In that mode OpenUI adds its own devtools to
the page, which it loads from a CDN.
