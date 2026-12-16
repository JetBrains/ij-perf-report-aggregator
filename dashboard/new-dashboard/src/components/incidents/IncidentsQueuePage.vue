<template>
  <div class="flex flex-col gap-4 p-6">
    <div class="flex items-center justify-between gap-4">
      <h1 class="text-xl font-semibold">Quality incidents</h1>
      <Button
        label="Refresh"
        icon="pi pi-refresh"
        size="small"
        severity="secondary"
        :loading="loading"
        @click="load()"
      />
    </div>

    <div class="flex flex-wrap items-end gap-3">
      <SelectButton
        v-model="queue"
        :options="queueOptions"
        option-label="label"
        option-value="value"
        :allow-empty="false"
      />
      <InputText
        v-model="q"
        placeholder="Build, SHA, test, issue or investigation"
        class="w-80"
        @keyup.enter="load()"
      />
    </div>

    <div
      v-if="error"
      class="rounded border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-300"
    >
      {{ error }}
    </div>

    <DataTable
      :value="items"
      :loading="loading"
      striped-rows
      row-hover
      class="p-datatable-sm"
      data-key="key"
      @row-click="(event) => router.push(incidentLink(event.data.key))"
    >
      <template #empty>
        <span class="text-sm text-gray-500">No incidents.</span>
      </template>
      <Column
        header="Incident"
        :style="{ width: '20rem' }"
      >
        <template #body="{ data }">
          <IncidentBadge
            :incident-key="data.key"
            :status="data.status"
            :health="data.health"
            :resolution="data.resolution"
          />
        </template>
      </Column>
      <Column
        field="title"
        header="Title"
      />
      <Column
        header="Severity"
        :style="{ width: '9rem' }"
      >
        <template #body="{ data }">{{ SEVERITY_LABELS[data.severity as Severity] }}</template>
      </Column>
      <Column
        header="Owner"
        :style="{ width: '10rem' }"
      >
        <template #body="{ data }">{{ data.ownerTeam ?? "—" }}</template>
      </Column>
      <Column
        header="Assignee"
        :style="{ width: '12rem' }"
      >
        <template #body="{ data }">{{ data.triageAssignee ?? "—" }}</template>
      </Column>
      <Column
        header="Next step"
        :style="{ width: '14rem' }"
      >
        <template #body="{ data }">{{ data.nextAction ?? "—" }}</template>
      </Column>
      <Column
        header="Last seen"
        :style="{ width: '8rem' }"
      >
        <template #body="{ data }">{{ data.lastSeen?.slice(0, 10) ?? "—" }}</template>
      </Column>
    </DataTable>
    <div
      v-if="nextCursor"
      class="flex justify-center"
    >
      <Button
        label="Load more"
        size="small"
        severity="secondary"
        outlined
        :loading="loading"
        @click="load(nextCursor)"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from "vue"
import { useRoute, useRouter } from "vue-router"
import { errorText, IncidentsClient, incidentLink, Queue, QUEUE_LABELS, Severity, SEVERITY_LABELS, Summary } from "./incidentsApi"
import IncidentBadge from "./IncidentBadge.vue"

const router = useRouter()
const route = useRoute()
const client = new IncidentsClient()

type QueueChoice = Queue | "ALL"
const queueOptions = [{ label: "All open", value: "ALL" }, ...Object.entries(QUEUE_LABELS).map(([value, label]) => ({ value, label }))]
const queue = ref<QueueChoice>((route.query["queue"] as QueueChoice | undefined) ?? "ALL")
const q = ref((route.query["q"] as string | undefined) ?? "")
const items = ref<Summary[]>([])
const nextCursor = ref<string | undefined>()
const loading = ref(false)
const error = ref<string | null>(null)

async function load(cursor?: string) {
  loading.value = true
  error.value = null
  try {
    const page = await client.list({ queue: queue.value === "ALL" ? undefined : queue.value, q: q.value.trim() || undefined, cursor })
    items.value = cursor ? [...items.value, ...page.items] : page.items
    nextCursor.value = page.nextCursor
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loading.value = false
  }
}

watch(
  queue,
  (value) => {
    void router.replace({ query: { ...route.query, queue: value === "ALL" ? undefined : value } })
    void load()
  },
  { immediate: true }
)
</script>
