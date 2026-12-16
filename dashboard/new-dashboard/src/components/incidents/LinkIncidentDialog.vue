<template>
  <Dialog
    v-model:visible="visible"
    modal
    header="Track this change in an incident"
    :style="{ width: '42rem' }"
  >
    <div class="flex flex-col gap-5 text-sm">
      <div
        v-if="observation"
        class="flex flex-col gap-1 rounded border border-gray-200 dark:border-gray-700 p-3"
      >
        <span class="font-medium">{{ observation.point.series.project }} · {{ observation.point.series.metric }}</span>
        <span class="text-gray-500 dark:text-gray-400">
          Build {{ observation.point.run.buildId }}<template v-if="observation.previousRun"> compared with {{ observation.previousRun.buildId }}</template> ·
          {{ observation.point.series.machine }} · {{ observation.point.series.branch }}
        </span>
        <span v-if="observation.before">
          {{ formatValue(observation.before.value, observation.point.series.unit) }} →
          {{ formatValue(observation.after.value, observation.point.series.unit) }}
          <span class="font-medium">{{ formatDelta(observation.before.value, observation.after.value, observation.point.series.unit) }}</span>
        </span>
        <span
          v-if="smallChange"
          class="text-xs text-gray-500 dark:text-gray-400"
        >
          A small change: check that it is not noise before you open an incident for it.
        </span>
      </div>

      <div
        v-if="error"
        class="rounded border border-red-200 bg-red-50 p-2 text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-300"
      >
        {{ error }}
      </div>
      <div
        v-if="done"
        class="rounded border border-green-200 bg-green-50 p-2 text-green-800 dark:border-green-800 dark:bg-green-950 dark:text-green-300"
      >
        {{ done.text }}
        <router-link
          :to="incidentLink(done.key)"
          class="font-semibold underline"
          >{{ done.key }}</router-link
        >
      </div>

      <span v-if="loading">Looking for incidents of the same problem…</span>

      <section
        v-if="candidates.length > 0"
        class="flex flex-col gap-2"
      >
        <div class="flex flex-col">
          <span class="font-medium">Possibly already tracked</span>
          <span class="text-xs text-gray-500 dark:text-gray-400">Open incidents with the same series, change range or commit as this point.</span>
        </div>
        <div
          v-for="candidate in candidates"
          :key="candidate.incident.key"
          class="flex items-start justify-between gap-3 rounded border border-gray-200 dark:border-gray-700 p-3"
        >
          <div class="flex flex-col gap-1">
            <IncidentBadge
              :incident-key="candidate.incident.key"
              :status="candidate.incident.status"
              :health="candidate.incident.health"
              :severity="candidate.incident.severity"
              :resolution="candidate.incident.resolution"
            />
            <span>{{ candidate.incident.title }}</span>
            <span
              v-for="reason in candidate.basis"
              :key="reason"
              class="text-xs text-gray-500 dark:text-gray-400"
              >{{ plainBasis(reason) }}</span
            >
            <span
              v-if="candidate.differences.length > 0"
              class="text-xs text-gray-500 dark:text-gray-400"
              >Differs: {{ candidate.differences.map(plainBasis).join("; ") }}</span
            >
          </div>
          <Button
            class="shrink-0"
            :label="`Add to ${candidate.incident.key}`"
            :disabled="busy || signal == null || candidate.incident.status === 'RESOLVED'"
            @click="link(candidate.incident.key)"
          />
        </div>
      </section>

      <section
        v-if="otherIncidents.length > 0"
        class="flex flex-col gap-2"
      >
        <span class="font-medium">{{ candidates.length > 0 ? "Or add to another open incident" : "Add to an open incident" }}</span>
        <div class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2">
          <Select
            v-model="otherKey"
            :options="otherIncidents"
            option-label="label"
            option-value="key"
            filter
            placeholder="Find an incident by key or title"
            class="w-full min-w-0"
            :pt="SELECT_PT"
          >
            <template #dropdownicon>
              <ChevronDownIcon class="h-4 w-4" />
            </template>
          </Select>
          <Button
            label="Add"
            :disabled="busy || signal == null || otherKey == null"
            @click="otherKey && link(otherKey)"
          />
        </div>
      </section>

      <section class="flex flex-col gap-2">
        <span class="font-medium">{{ candidates.length > 0 || otherIncidents.length > 0 ? "Or open a new incident" : "Open a new incident" }}</span>
        <InputText
          v-model="title"
          placeholder="What changed"
          class="w-full"
        />
        <div class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2">
          <Select
            v-model="severity"
            :options="severityOptions"
            option-label="label"
            option-value="value"
            class="w-full min-w-0"
            :pt="SELECT_PT"
          >
            <template #dropdownicon>
              <ChevronDownIcon class="h-4 w-4" />
            </template>
          </Select>
          <Button
            label="Create incident"
            :disabled="busy || title.trim() === '' || signal == null"
            @click="create"
          />
        </div>
        <span class="text-xs text-gray-500 dark:text-gray-400">
          <template v-if="ownerTeam">Owner team: <span class="font-medium text-gray-700 dark:text-gray-200">{{ ownerTeam }}</span> (from the test's metadata)</template>
          <template v-else>Owner team: not set in the test's metadata</template>
        </span>
      </section>
    </div>
  </Dialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from "vue"
import {
  Candidate,
  ChartPoint,
  errorText,
  formatDelta,
  formatValue,
  IncidentsClient,
  incidentLink,
  Observation,
  PerfSignal,
  plainBasis,
  Severity,
  SEVERITY_LABELS,
} from "./incidentsApi"
import IncidentBadge from "./IncidentBadge.vue"
import { SELECT_PT } from "./selectPassThrough"

const { point, ownerTeam } = defineProps<{ point: ChartPoint; ownerTeam: string | null }>()
const visible = defineModel<boolean>("visible", { required: true })
const emit = defineEmits<{ linked: [key: string] }>()

/** Below this relative change a point is likely noise: the dialog says so. */
const SMALL_CHANGE_PERCENT = 5

const client = new IncidentsClient()
const observation = ref<Observation | null>(null)
const signal = ref<PerfSignal | null>(null)
const candidates = ref<Candidate[]>([])
const openIncidents = ref<{ key: string; label: string }[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref<string | null>(null)
const done = ref<{ key: string; text: string } | null>(null)

const otherKey = ref<string | null>(null)
const title = ref("")
const severity = ref<Severity>("UNRATED")
const severityOptions = Object.entries(SEVERITY_LABELS).map(([value, label]) => ({ value, label: `Severity: ${label}` }))

const otherIncidents = computed(() => openIncidents.value.filter((incident) => !candidates.value.some((candidate) => candidate.incident.key === incident.key)))
const smallChange = computed(() => {
  const o = observation.value
  if (o?.before == undefined || o.before.value <= 0) return false
  return Math.abs((100 * (o.after.value - o.before.value)) / o.before.value) < SMALL_CHANGE_PERCENT
})

onMounted(async () => {
  try {
    observation.value = await client.point(point)
    const o = observation.value
    const delta = o.before ? formatDelta(o.before.value, o.after.value, o.point.series.unit) : null
    title.value = `${o.point.series.metric} of ${o.point.series.project}${delta ? ` changed ${delta}` : ""}`
    const receipt = await client.observe(point)
    signal.value = { type: "PERF_POINT", signalId: receipt.signalId }
    const [found, open] = await Promise.all([client.candidates(signal.value), client.list({ queue: "OPEN" })])
    candidates.value = found.items
    openIncidents.value = open.items.filter((incident) => incident.status !== "RESOLVED").map((incident) => ({ key: incident.key, label: `${incident.key} · ${incident.title}` }))
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loading.value = false
  }
})

async function act(action: () => Promise<{ key: string; text: string }>) {
  busy.value = true
  error.value = null
  try {
    done.value = await action()
    emit("linked", done.value.key)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

function link(key: string) {
  const current = signal.value
  if (current == null) return
  void act(async () => {
    const { etag } = await client.get(key)
    await client.write(key, "/signals", { signal: current, role: "AFFECTED" }, etag)
    return { key, text: "This point is now tracked in" }
  })
}

function create() {
  const current = signal.value
  if (current == null) return
  void act(async () => {
    const { value } = await client.create({
      title: title.value.trim(),
      kind: "PERF_REGRESSION",
      primary: current,
      severity: severity.value,
      ...(ownerTeam ? { ownerTeam } : {}),
    })
    return { key: value.summary.key, text: "Opened" }
  })
}
</script>
