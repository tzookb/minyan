import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SidebarMenuButton } from "@/components/ui/sidebar"
import { setTheme, themes, useTheme } from "@/lib/theme"

export function ThemeMenu() {
  const theme = useTheme()
  const current = themes.find((t) => t.id === theme) ?? themes[0]

  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<SidebarMenuButton className="text-muted-foreground" />}>
        <current.icon />
        {current.name} theme
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" side="top" className="w-40">
        <DropdownMenuRadioGroup value={theme} onValueChange={setTheme}>
          {themes.map((t) => (
            <DropdownMenuRadioItem key={t.id} value={t.id} closeOnClick>
              <t.icon />
              {t.name}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
