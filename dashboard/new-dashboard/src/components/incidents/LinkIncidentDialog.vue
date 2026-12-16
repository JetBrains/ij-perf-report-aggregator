<template>
  <Dialog
    v-model:visible="visible"
    modal
    header="Add to incident"
    :style="{ width: '44rem' }"
  >
    <div class="flex flex-col gap-4 text-sm">
      <div
        v-if="observation"
        class="flex flex-col gap-1 rounded border border-gray-200 dark:border-gray-700 p-3"
      >
        <span class="font-medium">{{ observation.point.series.project }} · {{ observation.point.series.metric }}</span>
        <span>
          Build {{ observation.point.run.buildId }}
          <template v-if="observation.previousRun">after {{ observation.previousRun.buildId }}</template>
          · {{ observation.point.series.machine }} · {{ observation.point.series.branch }}
        </span>
        <span v-if="observation.before">
          {{ formatValue(observation.before.value, observation.point.series.unit) }} →
          {{ formatValue(observation.after.value, observation.point.series.unit) }}
          <span class="font-medium">{{ formatDelta(observation.before.value, observation.after.value, observation.point.series.unit) }}</span>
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

      <section class="flex flex-col gap-2">
        <span class="font-medium">Candidates</span>
        <span v-if="loading">Looking for incidents of the same change…</span>
        <span v-else-if="candidates.length === 0">No incident shares this series, change range or commit.</span>
        <div
          v-for="candidate in candidates"
          :key="candidate.incident.key"
          class="flex flex-col gap-1.5 rounded border border-gray-200 dark:border-gray-700 p-3"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="flex flex-col gap-1">
              <IncidentBadge
                :incident-key="candidate.incident.key"
                :status="candidate.incident.status"
                :health="candidate.incident.health"
                :severity="candidate.incident.severity"
                :resolution="candidate.incident.resolution"
              />
              <span>{{ candidate.incident.title }}</span>
            </div>
            <Button
              size="small"
              label="Link"
              :disabled="busy || candidate.incident.status === 'RESOLVED'"
              @click="link(candidate.incident.key)"
            />
          </div>
          <ul class="list-disc ml-5">
            <li
              v-for="basis in candidate.basis"
              :key="basis"
            >
              {{ basis }}
            </li>
          </ul>
          <span
            v-if="candidate.differences.length > 0"
            class="text-xs"
            >Differs: {{ candidate.differences.join("; ") }}</span
          >
        </div>
      </section>

      <section class="flex flex-col gap-2">
        <span class="font-medium">Link to an incident by key</span>
        <div class="flex gap-2 items-center">
          <InputText
            v-model="otherKey"
            placeholder="QI-12"
            class="w-32 font-mono"
          />
          <Select
            v-model="role"
            :options="roleOptions"
            option-label="label"
            option-value="value"
            class="w-44"
          />
          <InputText
            v-model="reason"
            placeholder="Why (optional)"
            class="flex-1"
          />
          <Button
            size="small"
            label="Link"
            :disabled="busy || !/^QI-[1-9][0-9]*$/.test(otherKey.trim())"
            @click="link(otherKey.trim())"
          />
        </div>
      </section>

      <section class="flex flex-col gap-2">
        <span class="font-medium">New incident</span>
        <InputText
          v-model="title"
          placeholder="What changed"
        />
        <div class="flex gap-2 items-center">
          <Select
            v-model="severity"
            :options="severityOptions"
            option-label="label"
            option-value="value"
            class="w-44"
          />
          <InputText
            v-model="ownerTeam"
            placeholder="Owner team (optional)"
            class="flex-1"
          />
          <Button
            size="small"
            label="Create"
            :disabled="busy || title.trim() === '' || signal == null"
            @click="create"
          />
        </div>
      </section>
    </div>
  </Dialog>
</template>

<script setup lang="ts">
import { onMounted, ref } from "vue"
import {
  Candidate,
  ChartPoint,
  errorText,
  formatDelta,
  formatValue,
  IncidentsClient,
  incidentLink,
  LinkRole,
  Observation,
  PerfSignal,
  Severity,
  SEVERITY_LABELS,
} from "./incidentsApi"
import IncidentBadge from "./IncidentBadge.vue"

const { point } = defineProps<{ point: ChartPoint }>()
const visible = defineModel<boolean>("visible", { required: true })
const emit = defineEmits<{ linked: [key: string] }>()

const client = new IncidentsClient()
const observation = ref<Observation | null>(null)
const signal = ref<PerfSignal | null>(null)
const candidates = ref<Candidate[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref<string | null>(null)
const done = ref<{ key: string; text: string } | null>(null)

const otherKey = ref("")
const role = ref<Exclude<LinkRole, "PRIMARY">>("AFFECTED")
const roleOptions = [
  { label: "Affected", value: "AFFECTED" },
  { label: "Supporting", value: "SUPPORTING" },
  { label: "Control", value: "CONTROL" },
]
const reason = ref("")
const title = ref("")
const severity = ref<Severity>("UNRATED")
const severityOptions = Object.entries(SEVERITY_LABELS).map(([value, label]) => ({ value, label }))
const ownerTeam = ref("")

onMounted(async () => {
  try {
    observation.value = await client.point(point)
    const o = observation.value
    const delta = o.before ? formatDelta(o.before.value, o.after.value, o.point.series.unit) : null
    title.value = `${o.point.series.metric} of ${o.point.series.project}${delta ? ` changed ${delta}` : ""}`
    const receipt = await client.observe(point)
    signal.value = { type: "PERF_POINT", signalId: receipt.signalId }
    const found = await client.candidates(signal.value)
    candidates.value = found.items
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
    const body = { signal: current, role: role.value, ...(reason.value.trim() ? { reason: reason.value.trim() } : {}) }
    await client.write(key, "/signals", body, etag)
    return { key, text: "Linked to" }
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
      ...(ownerTeam.value.trim() ? { ownerTeam: ownerTeam.value.trim() } : {}),
    })
    return { key: value.summary.key, text: "Created" }
  })
}
</script>
