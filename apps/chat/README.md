# Chat

What the apps share: the chat page, its HTTP API and the agent runs behind it. [`web`](../web) shows it in a
browser and [`desktop`](../desktop) in a window. An app calls `chat.New` with its models, its tools and
a `chat.Store` for the conversations.

The page's source is in `ui/` and its build, which is committed, in `dist/`. After changing `ui/`:

```sh
cd apps/chat/ui && npm install && npm run build
```

For live reload, start the web app and then `npm run dev` here.
