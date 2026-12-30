# minyan web chat

A chat app in the browser: saved conversations, streamed replies, attached files, and a model you can
change in the middle of a conversation.

```sh
cd apps/web
ANTHROPIC_API_KEY=... go run .   # then open http://127.0.0.1:8080
```

It has no login, so it only answers this machine. The model has a bash tool that runs commands as
you, without asking.

The page's source is in `ui/` and its build, which is committed, in `dist/`. After changing `ui/`:

```sh
cd apps/web/ui && npm install && npm run build
```
