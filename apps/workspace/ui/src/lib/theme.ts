import * as React from "react"
import { MonitorIcon, MoonIcon, SunIcon } from "lucide-react"

declare global {
  interface Window {
    applyTheme: () => void // index.html
  }
}

export const themes = [
  { id: "system", name: "System", icon: MonitorIcon },
  { id: "light", name: "Light", icon: SunIcon },
  { id: "dark", name: "Dark", icon: MoonIcon },
]

const listeners = new Set<() => void>()

export function setTheme(id: string) {
  if (id === "system") localStorage.removeItem("theme")
  else localStorage.setItem("theme", id)
  window.applyTheme()
  listeners.forEach((changed) => changed())
}

export function useTheme() {
  return React.useSyncExternalStore(
    (changed) => {
      listeners.add(changed)
      return () => listeners.delete(changed)
    },
    () => localStorage.getItem("theme") ?? "system"
  )
}
