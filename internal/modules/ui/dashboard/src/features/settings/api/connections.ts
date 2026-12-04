import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api, keys } from "@/lib/api-client"
import type * as c from "@/types/api"

export function useConnections(workspace: string) {
  return useQuery({
    queryKey: ["connections", workspace],
    queryFn: () => api.connections(workspace),
    refetchInterval: 5000,
  })
}

export function useSetConnectionMode() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: api.setConnectionMode,
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["connections"] })
    },
  })
}

export function useRestartConnectionConsumer() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (consumer: c.ConnectionConsumer) => {
      const result = await api.restartSome(consumer.workspace, [consumer.service])
      if (result.failed.length > 0) throw new Error(`Restart failed: ${result.failed.join(", ")}`)
      return result
    },
    onSettled: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["connections"] }),
        client.invalidateQueries({ queryKey: keys.workspaces }),
      ])
    },
  })
}
