<template>
  <div class="flex max-w-5xl flex-col gap-5 p-6 text-sm">
    <router-link
      :to="INCIDENTS_ROUTE"
      class="text-primary dark:text-primary-dark"
      >← All incidents</router-link
    >
    <div
      v-if="error"
      class="rounded border border-red-200 bg-red-50 p-3 text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-300"
    >
      {{ error }}
    </div>
    <span v-if="current == null && error == null">Loading…</span>

    <template v-if="current">
      <header class="flex flex-col gap-1.5">
        <div class="flex items-center justify-between gap-3">
          <IncidentBadge
            :incident-key="incident.summary.key"
            :status="incident.summary.status"
            :health="incident.summary.health"
            :severity="incident.summary.severity"
            :resolution="incident.summary.resolution"
          />
          <a
            :href="incident.summary.url"
            target="_blank"
            class="text-primary dark:text-primary-dark"
            >Open in Detective ↗</a
          >
        </div>
        <h1 class="text-xl font-semibold">{{ incident.summary.title }}</h1>
        <span class="text-gray-500 dark:text-gray-400">
          Owner: <span class="text-gray-800 dark:text-gray-200">{{ incident.summary.ownerTeam ?? "not set" }}</span> · Assignee:
          <span class="text-gray-800 dark:text-gray-200">{{ incident.summary.triageAssignee ?? "nobody" }}</span>
          <template v-if="impact"> · {{ impact }}</template>
        </span>
        <span
          v-if="incident.summary.resolutionReason"
          class="text-gray-500 dark:text-gray-400"
          >Resolved: {{ incident.summary.resolutionReason }}</span
        >
      </header>

      <div
        v-if="step"
        class="flex items-center justify-between gap-3 rounded border border-gray-200 bg-gray-50 px-4 py-3 dark:border-gray-700 dark:bg-gray-900"
      >
        <span><span class="font-medium">Next step:</span> {{ step.reason }}</span>
        <Button
          v-if="step.action"
          :label="step.label"
          @click="openAction = step.action ?? null"
        />
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <Button
          v-for="action in actions.toolbar"
          :key="action"
          :label="ACTION_LABELS[action]"
          outlined
          @click="openAction = action"
        />
        <Button
          v-if="actions.more.length > 0"
          label="More"
          icon="pi pi-chevron-down"
          icon-pos="right"
          text
          @click="toggleMore"
        />
        <Menu
          ref="moreMenu"
          :model="moreItems"
          popup
        />
      </div>

      <IncidentSignals
        :incident="incident"
        @detach="detach"
      />

      <section
        v-if="evidence.length > 0"
        class="flex flex-col gap-1.5"
      >
        <h2 class="font-semibold">Cause and fix</h2>
        <span
          v-for="item in evidence"
          :key="item.id"
        >
          <span class="font-medium">{{ evidenceLabel(item) }}</span>
          <a
            v-if="item.record.commit"
            :href="item.record.commit.url ?? item.record.sourceUrl"
            target="_blank"
            class="ml-1 font-mono"
            >{{ item.record.commit.sha.slice(0, 10) }}</a
          >
          — {{ item.record.basis }}
          <a
            v-if="item.record.sourceUrl && !item.record.commit"
            :href="item.record.sourceUrl"
            target="_blank"
            class="text-primary dark:text-primary-dark"
            >link</a
          >
          <span class="text-gray-500 dark:text-gray-400"> · {{ item.actor }}</span>
        </span>
      </section>

      <section
        v-if="(incident.investigations ?? []).length > 0"
        class="flex flex-col gap-1.5"
      >
        <h2 class="font-semibold">Investigations</h2>
        <div class="flex flex-col divide-y divide-gray-200 rounded border border-gray-200 dark:divide-gray-700 dark:border-gray-700">
          <div
            v-for="investigation in incident.investigations"
            :key="investigation.id"
            class="flex flex-col gap-1 px-3 py-2"
          >
            <div class="flex items-center justify-between gap-3">
              <span class="flex items-center gap-2">
                <span class="font-medium">{{ investigationRow(investigation).kind }}</span>
                <span
                  class="rounded px-1.5 py-0.5 text-xs font-medium"
                  :class="investigationRow(investigation).tone"
                  >{{ investigationRow(investigation).state }}</span
                >
              </span>
              <a
                :href="investigation.url"
                target="_blank"
                class="text-primary dark:text-primary-dark"
                >Open</a
              >
            </div>
            <span
              v-if="investigation.result"
              class="whitespace-pre-line text-gray-600 dark:text-gray-300"
              >{{ investigation.result }}</span
            >
          </div>
        </div>
      </section>

      <section
        v-if="(incident.issues ?? []).length > 0"
        class="flex flex-col gap-1.5"
      >
        <h2 class="font-semibold">Issues</h2>
        <span
          v-for="issue in incident.issues"
          :key="issue.issueKey"
        >
          <a
            :href="issue.url"
            target="_blank"
            class="font-medium text-primary dark:text-primary-dark"
            >{{ issue.issueKey }}</a
          >
          <span class="text-gray-500 dark:text-gray-400">
            · {{ issue.role === "PRIMARY" ? "main issue" : "related" }} · {{ issue.stale ? "not synced from YouTrack yet" : (issue.state ?? "no state") }}</span
          >
        </span>
      </section>

      <section class="flex flex-col gap-1.5">
        <h2 class="font-semibold">History</h2>
        <div class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
          <template
            v-for="item in shownHistory"
            :key="item.id"
          >
            <span
              v-tooltip.top="item.at"
              class="text-gray-500 dark:text-gray-400"
              >{{ shortTime(item.at) }}</span
            >
            <span>
              <span class="font-medium">{{ actorName(item.actor) }}</span> {{ activityText(item, incident) }}
              <span
                v-if="item.reason"
                class="text-gray-500 dark:text-gray-400"
                >— “{{ item.reason }}”</span
              >
            </span>
          </template>
        </div>
        <button
          v-if="history.length > HISTORY_SHOWN && !allHistory"
          class="self-start text-primary dark:text-primary-dark"
          @click="allHistory = true"
        >
          Show all {{ history.length }} entries
        </button>
      </section>

      <IncidentActionDialog
        v-if="openAction"
        :visible="true"
        :action="openAction"
        :incident="incident"
        :etag="current.etag"
        @update:visible="(shown) => !shown && (openAction = null)"
        @done="applied"
        @deleted="router.push(INCIDENTS_ROUTE)"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import { MenuMethods } from "openvue/menu"
import { computed, ref, useTemplateRef, watch } from "vue"
import { useRouter } from "vue-router"
import { activityText, actorName, investigationRow, shortTime } from "./activityText"
import { ACTION_LABELS, IncidentAction, nextStep, offeredActions } from "./incidentActions"
import { Activity, errorText, Incident, IncidentsClient, INCIDENTS_ROUTE, Versioned } from "./incidentsApi"
import IncidentActionDialog from "./IncidentActionDialog.vue"
import IncidentBadge from "./IncidentBadge.vue"
import IncidentSignals from "./IncidentSignals.vue"

const { incidentKey } = defineProps<{ incidentKey: string }>()

const HISTORY_SHOWN = 5
const EVIDENCE_LABELS: Record<string, string> = { CAUSE: "Suspected cause", FIX: "Fix", REVERT: "Revert", NOTE: "Note" }
const EVIDENCE_ORDER = ["CAUSE", "FIX", "REVERT", "NOTE"]

type EvidenceItem = NonNullable<Incident["evidence"]>[number]

const router = useRouter()
const client = new IncidentsClient()
const current = ref<Versioned<Incident> | null>(null)
const history = ref<Activity[]>([])
const allHistory = ref(false)
const error = ref<string | null>(null)
const openAction = ref<IncidentAction | null>(null)
const moreMenu = useTemplateRef<MenuMethods>("moreMenu")

const incident = computed(() => current.value?.value as Incident)
const step = computed(() => nextStep(incident.value))
const actions = computed(() => offeredActions(incident.value))
const moreItems = computed(() => actions.value.more.map((action) => ({ label: ACTION_LABELS[action], command: () => (openAction.value = action) })))
const shownHistory = computed(() => (allHistory.value ? history.value : history.value.slice(0, HISTORY_SHOWN)))
const impact = computed(() => {
  const i = incident.value.impact
  if (i == undefined) return null
  return [count(i.tests, "test", "tests"), count(i.branches, "branch", "branches"), count(i.environments, "environment", "environments")].join(", ")
})
const evidence = computed(() =>
  (incident.value.evidence ?? []).filter((e) => EVIDENCE_ORDER.includes(roleOf(e))).toSorted((a, b) => EVIDENCE_ORDER.indexOf(roleOf(a)) - EVIDENCE_ORDER.indexOf(roleOf(b)))
)

function count(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

function roleOf(item: EvidenceItem): string {
  return item.record.commit?.role ?? item.record.kind
}

function evidenceLabel(item: EvidenceItem): string {
  return EVIDENCE_LABELS[roleOf(item)] ?? roleOf(item).toLowerCase()
}

function toggleMore(event: MouseEvent) {
  moreMenu.value?.toggle(event)
}

async function load() {
  error.value = null
  try {
    current.value = await client.get(incidentKey)
    await loadHistory()
  } catch (e) {
    error.value = errorText(e)
  }
}

async function loadHistory() {
  const page = await client.history(incidentKey)
  history.value = page.items.toReversed()
}

async function applied(result: Versioned<Incident>) {
  current.value = result
  await loadHistory()
}

async function detach(linkId: string) {
  const reason = globalThis.prompt("Why does this point not belong to the incident?")
  if (!reason || current.value == null) return
  try {
    await applied(await client.write(incidentKey, `/signals/${encodeURIComponent(linkId)}/detach`, { reason }, current.value.etag))
  } catch (e) {
    error.value = errorText(e)
  }
}

watch(() => incidentKey, load, { immediate: true })
</script>
