const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent)

// Every shortcut is ⌘ (Ctrl elsewhere) plus one of these. ⌘N and ⌘T would be the obvious picks for a
// new chat and the theme, but browsers keep those for themselves.
export const shortcuts = {
  actions: { key: "k" },
  newChat: { key: "o", shift: true },
  chats: { key: "f", shift: true },
  model: { key: "/" },
  attach: { key: "u" },
  theme: { key: "l", shift: true },
  sidebar: { key: "b" }, // handled by components/ui/sidebar.tsx
} satisfies Record<string, { key: string; shift?: boolean }>

export type Shortcut = keyof typeof shortcuts

export function shortcutLabel(name: Shortcut) {
  const s: { key: string; shift?: boolean } = shortcuts[name]
  const key = s.key.toUpperCase()
  return isMac ? `${s.shift ? "⇧" : ""}⌘${key}` : `Ctrl ${s.shift ? "Shift " : ""}${key}`
}

export function matches(e: KeyboardEvent, name: Shortcut) {
  const s: { key: string; shift?: boolean } = shortcuts[name]
  if (!(isMac ? e.metaKey : e.ctrlKey) || e.altKey) return false
  // On many keyboards "/" itself needs shift.
  return e.key.toLowerCase() === s.key && (s.key === "/" || e.shiftKey === !!s.shift)
}
