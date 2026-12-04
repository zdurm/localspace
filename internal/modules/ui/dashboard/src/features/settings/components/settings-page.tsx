import { Link } from "@tanstack/react-router"
import {
  BotIcon,
  GaugeIcon,
  GlobeIcon,
  InfoIcon,
  LockIcon,
  NetworkIcon,
  PaletteIcon,
  PuzzleIcon,
  RotateCwIcon,
  SquareTerminalIcon,
  type LucideIcon,
} from "lucide-react"
import { Skeleton } from "skullet/react"

import { useSettings } from "@/api/settings"
import type * as c from "@/types/api"
import { sampleSettings } from "@/lib/samples"
import { TerminalFields } from "@/components/terminal/terminal-settings"
import { TextSizeField, ThemeField } from "@/features/settings/components/appearance-fields"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { FieldGroup } from "@/components/ui/field"
import { cn } from "cn"
import { AboutSection } from "@/features/settings/components/about-section"
import { DNSSection, HTTPSSection } from "@/features/settings/components/machine-sections"
import { MCPSection } from "@/features/settings/components/mcp-section"
import { PluginsSection } from "@/features/settings/components/plugins-section"
import { ProxyForm } from "@/features/settings/components/proxy-form"
import { ProxyRestartSection } from "@/features/settings/components/proxy-restart-section"
import { Section } from "@/features/settings/components/section"
import { ConnectionsSection } from "@/features/settings/components/connections-section"
import { UsageSection } from "@/features/settings/components/usage-section"

/** The settings page's sections, in its menu's order; each is a path, /settings/<section>. */
export const sections = [
  "public-urls",
  "connections",
  "dns",
  "https",
  "plugins",
  "mcp",
  "usage",
  "appearance",
  "terminal",
  "about",
] as const

export type SectionName = (typeof sections)[number]

const isSection = (s: string): s is SectionName => (sections as readonly string[]).includes(s)

const menu: Record<SectionName, { label: string; icon: LucideIcon; scope: string }> = {
  "public-urls": { label: "Public URLs", icon: GlobeIcon, scope: "This machine" },
  connections: { label: "Connections", icon: NetworkIcon, scope: "This machine" },
  dns: { label: "DNS", icon: NetworkIcon, scope: "This machine" },
  https: { label: "HTTPS", icon: LockIcon, scope: "This machine" },
  plugins: { label: "Plugins", icon: PuzzleIcon, scope: "This machine" },
  mcp: { label: "MCP", icon: BotIcon, scope: "This machine" },
  usage: { label: "Usage history", icon: GaugeIcon, scope: "This machine" },
  appearance: { label: "Appearance", icon: PaletteIcon, scope: "This browser" },
  terminal: { label: "Terminal", icon: SquareTerminalIcon, scope: "This browser" },
  about: { label: "About", icon: InfoIcon, scope: "localspace" },
}

/**
 * SettingsPage is a menu of sections on the left and the chosen one on the right: what this machine keeps in
 * config.yaml (public URLs, DNS), the same for the CLI, what this browser keeps (appearance, terminals), and what this
 * localspace is (about).
 */
export function SettingsPage({ section: param }: { section: string }) {
  const section: SectionName = isSection(param) ? param : "public-urls"
  const settings = useSettings()

  return (
    <div className="grid gap-8 md:grid-cols-[13rem_1fr]">
      <nav aria-label="Settings" className="flex flex-col gap-4">
        <h1 className="px-2 font-heading text-2xl font-semibold">Settings</h1>
        {["This machine", "This browser", "localspace"].map((scope) => (
          <div key={scope} className="flex flex-col gap-1">
            <span className="px-2 text-xs font-medium text-muted-foreground">{scope}</span>
            {sections
              .filter((s) => menu[s].scope === scope)
              .map((s) => {
                const Icon = menu[s].icon

                return (
                  <Link
                    key={s}
                    to="/settings/$section"
                    params={{ section: s }}
                    aria-current={s === section ? "page" : undefined}
                    className={cn(
                      "flex items-center gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-muted",
                      s === section && "bg-muted font-medium"
                    )}
                  >
                    <Icon className="size-4 text-muted-foreground" />
                    {menu[s].label}
                    {settings.data && needsSetup(s, settings.data) && (
                      <span className="ml-auto size-2 rounded-full bg-amber-500" aria-label="needs setup" />
                    )}
                  </Link>
                )
              })}
          </div>
        ))}
      </nav>
      <div className="flex max-w-3xl min-w-0 flex-col gap-6">
        {settings.data && <Restart workspaces={settings.data.restart ?? []} />}
        {section === "public-urls" && (
          <>
            <Section
              title="Public URLs"
              description="How browsers reach a workspace's services. Running services keep the addresses they started with, which keep working, until they restart."
            >
              <Skeleton data={settings.data} sample={sampleSettings} label="Loading the settings">
                {(s) => <ProxyForm settings={s} />}
              </Skeleton>
            </Section>
            <ProxyRestartSection />
          </>
        )}
        {section === "dns" && (
          <Skeleton data={settings.data} sample={sampleSettings} label="Loading the DNS status">
            {(s) => (
              <div className="flex flex-col gap-6">
                <DNSSection dns={s.dns} />
                <Section title="DNS server" description="Where localspace's DNS server listens on 127.0.0.1.">
                  <ProxyForm settings={s} part="dns" />
                </Section>
              </div>
            )}
          </Skeleton>
        )}
        {section === "https" && (
          <Skeleton data={settings.data} sample={sampleSettings} label="Loading the HTTPS status">
            {(s) => (
              <div className="flex flex-col gap-6">
                <Section
                  title="HTTPS"
                  description="Whether public URLs are HTTPS, and the port the proxy serves them on."
                >
                  <ProxyForm settings={s} part="https" />
                </Section>
                <HTTPSSection ca={s.ca} />
              </div>
            )}
          </Skeleton>
        )}
        {section === "appearance" && (
          <Section title="Appearance" description="How the dashboard looks, kept in this browser.">
            <FieldGroup>
              <ThemeField />
              <TextSizeField />
            </FieldGroup>
          </Section>
        )}
        {section === "terminal" && (
          <Section
            title="Terminal"
            description="How every log and shell of the dashboard looks, kept in this browser; a terminal's own settings button changes the same."
          >
            <TerminalFields />
          </Section>
        )}
        {section === "connections" && <ConnectionsSection />}
        {section === "plugins" && <PluginsSection />}
        {section === "mcp" && <MCPSection />}
        {section === "usage" && <UsageSection />}
        {section === "about" && <AboutSection />}
      </div>
    </div>
  )
}

/**
 * needsSetup is a section whose one-time setup is not done: DNS the system does not send, a CA it does not trust
 * while a public URL is HTTPS.
 */
function needsSetup(section: SectionName, s: c.Settings) {
  if (section === "dns") {
    return s.dns.needed && !(s.dns.running && s.dns.resolver)
  }

  return section === "https" && s.ca !== undefined && s.ca.needed && !s.ca.trusted
}

/** Restart names the workspaces whose running services still answer at the public URLs they started with. */
function Restart({ workspaces }: { workspaces: string[] }) {
  if (workspaces.length === 0) {
    return null
  }

  return (
    <Alert className="border-amber-500/40 bg-amber-50 dark:bg-amber-500/10">
      <RotateCwIcon />
      <AlertTitle>Restart to move to the new URLs</AlertTitle>
      <AlertDescription>
        <p>
          {workspaces.map((w, i) => (
            <span key={w}>
              {i > 0 && ", "}
              <Link to="/workspaces/$name" params={{ name: w }} className="font-medium underline underline-offset-2">
                {w}
              </Link>
            </span>
          ))}{" "}
          {workspaces.length === 1 ? "runs" : "run"} at the addresses {workspaces.length === 1 ? "it" : "they"} started
          with, and those keep working. Restart from the workspace&apos;s page to move to the new URLs.
        </p>
      </AlertDescription>
    </Alert>
  )
}
