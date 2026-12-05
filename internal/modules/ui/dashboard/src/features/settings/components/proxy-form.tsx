import { zodResolver } from "@hookform/resolvers/zod"
import { useEffect } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toasts } from "@/lib/toasts"

import { Button } from "@/components/ui/button"
import { FieldGroup } from "@/components/ui/field"
import { Spinner } from "@/components/ui/spinner"
import { useSaveProxy } from "@/features/settings/api/settings"
import { HTTPSFields, URLFields } from "@/features/settings/components/proxy-fields"
import { PortField } from "@/features/settings/components/form-controls"
import { example, schema, type Form, type Part } from "@/features/settings/utils/proxy-form"
import type * as c from "@/types/api"

/** ProxyForm edits a part of how public URLs reach services; saving rewrites the proxy section of config.yaml. */
export function ProxyForm({ settings, part = "urls" }: { settings: c.Settings; part?: Part }) {
  const form = useForm<Form>({ resolver: zodResolver(schema), defaultValues: settings.proxy })
  // What the form holds now, field by field over the saved settings, for the preview and the fields shown.
  const values: Form = { ...settings.proxy, ...useWatch({ control: form.control }) }

  // A save, or a change from the CLI, brings new settings: the form starts from them again.
  useEffect(() => {
    form.reset(settings.proxy)
  }, [form, settings.proxy])

  const save = useSaveProxy()

  return (
    <form
      className="flex flex-col gap-6"
      onSubmit={(e) => {
        void form.handleSubmit((f) => {
          save.mutate(
            { ...schema.parse(f), root: settings.proxy.root },
            toasts((s) => `Public URLs now look like ${s.example}`)
          )
        })(e)
      }}
    >
      <FieldGroup>
        {part === "urls" && <URLFields control={form.control} values={values} lanIp={settings.dns.lanIp} />}
        {part === "dns" && <PortField control={form.control} name="dnsPort" label="DNS port" />}
        {part === "https" && <HTTPSFields control={form.control} />}
        {part !== "dns" && (
          <div className="rounded-lg bg-muted/50 px-3 py-2 text-sm">
            <span className="text-muted-foreground">A service booking of shop-a: </span>
            <code className="font-mono">{example(values, settings.dns.lanIp)}</code>
          </div>
        )}
      </FieldGroup>
      <div className="flex justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          disabled={!form.formState.isDirty}
          onClick={() => {
            form.reset(settings.proxy)
          }}
        >
          Reset
        </Button>
        <Button type="submit" disabled={!form.formState.isDirty || save.isPending}>
          {save.isPending && <Spinner data-icon="inline-start" />}
          Save
        </Button>
      </div>
    </form>
  )
}
