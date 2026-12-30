# Apps

Full apps built on the minyan library at the root of this repo.

| Folder | App | State |
|---|---|---|
| [`web`](web) | chat in the browser | works |
| [`desktop`](desktop) | desktop app | not started |

Mobile apps will get a folder here too.

Each app is a Go module of its own, so installing the library brings in no app code or app
dependencies. Its `go.mod` points at the library in this checkout:

```
replace github.com/tzookb/minyan => ../..
```

A change to the library is therefore in every app at once, and has to keep them building. Apps use
only the library's public API. Run Go commands in the app's folder.
