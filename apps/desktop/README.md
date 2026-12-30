# minyan desktop

A chat app with its own window, for Mac, Windows and Linux. Talk to any model: the big vendors with
your own API keys, or one that runs on your computer.

- **Models** of every vendor the library supports, side by side. Change the model in the middle of a chat.
- **Local models** from Ollama, LM Studio, llama.cpp and anything else with OpenAI's API: give its address.
- **Tools** from MCP servers. You are asked before a tool runs. Running commands on your computer is
  off until you turn it on, and then you are asked every time.
- **Private.** Chats are in a SQLite file on your computer and keys in its keychain. The app talks to the
  vendors and servers you add, and to nobody else.

## Run it

You need [Go](https://go.dev/dl/) 1.26 or later, and:

| System | Install first |
|---|---|
| macOS 12 or later | Xcode's command line tools: `xcode-select --install` |
| Windows 10 or 11 | nothing, unless [WebView2](https://developer.microsoft.com/microsoft-edge/webview2/) is missing (it comes with Windows 11) |
| Ubuntu 24.04, Debian 13 | `sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev` |

```sh
git clone https://github.com/tzookb/minyan
cd minyan/apps/desktop
go run .
```

The first start takes a minute or more, because everything is compiled. Then open **Settings**, add a vendor
or a local server, and pick models.

For Ollama, add "Local or custom server" with the address `http://localhost:11434`. Set its context
window to the one Ollama uses: beyond that it drops the start of the chat without saying so.

## Build an app to keep

| System | Command | Makes |
|---|---|---|
| macOS | `build/mac.sh` | `bin/minyan.app` |
| Windows | `go build -tags production -ldflags "-H windowsgui" -o bin/minyan.exe .` | `bin/minyan.exe` |
| Linux | `go build -tags production -o bin/minyan .` | `bin/minyan` |

Every pull request builds all three too: they are at the bottom of its
[CI run](https://github.com/tzookb/minyan/actions/workflows/ci.yml). None is signed, so macOS and Windows warn before the first start.

## Where things are

| | |
|---|---|
| `main.go` | the window, made with [Wails](https://v3.wails.io) |
| `app/` | everything else in Go: settings, vendors, keys, MCP servers, the SQLite file |
| [`../chat`](../chat) | the page and the chat behind it, shared with the web app |

Chats and settings are in `minyan/minyan.db` in your configuration folder: `~/Library/Application Support` on
macOS, `%AppData%` on Windows, `~/.config` on Linux. `-dir` chooses another folder. Without a
keychain, keys are in `keys.json` next to it, which only you can read.

Chats go through the `chat.Store` interface, so that a store that syncs can take SQLite's place.
