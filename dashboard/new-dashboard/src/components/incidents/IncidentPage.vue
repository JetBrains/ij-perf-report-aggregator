<template>
  <div class="flex flex-col gap-5 p-6 max-w-6xl">
    <router-link
      :to="INCIDENTS_ROUTE"
      class="text-sm text-primary dark:text-primary-dark"
      >← All incidents</router-link
    >
    <div
      v-if="error"
      class="rounded border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-300"
    >
      {{ error }}
    </div>
    <span v-if="current == null && error == null">Loading…</span>

    <template v-if="current">
      <div class="flex flex-col gap-2">
        <IncidentBadge
          :incident-key="current.value.summary.key"
          :status="current.value.summary.status"
          :health="current.value.summary.health"
          :severity="current.value.summary.severity"
          :resolution="current.value.summary.resolution"
        />
        <h1 class="text-xl font-semibold">{{ current.value.summary.title }}</h1>
        <div class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
          <span class="text-gray-500">Owner team</span><span>{{ current.value.summary.ownerTeam ?? "—" }}</span>
          <span class="text-gray-500">Assignee</span><span>{{ current.value.summary.triageAssignee ?? "—" }}</span>
          <span class="text-gray-500">Stage</span><span>{{ current.value.summary.stage?.toLowerCase().replaceAll("_", " ") ?? "—" }}</span>
          <span class="text-gray-500">Next step</span><span>{{ current.value.summary.nextAction ?? "—" }}</span>
          <template v-if="current.value.summary.resolutionReason">
            <span class="text-gray-500">Resolution</span><span>{{ current.value.summary.resolutionReason }}</span>
          </template>
          <template v-if="current.value.impact">
            <span class="text-gray-500">Impact</span>
            <span>{{ current.value.impact.tests }} tests · {{ current.value.impact.branches }} branches · {{ current.value.impact.environments }} environments</span>
          </template>
          <span class="text-gray-500">In Detective</span>
          <a
            :href="current.value.summary.url"
            target="_blank"
            class="underline"
            >{{ current.value.summary.url }}</a
          >
        </div>
      </div>

      <div class="flex flex-wrap gap-2">
        <Button
          v-for="action in offeredActions(current.value)"
          :key="action"
          :label="ACTION_LABELS[action]"
          size="small"
          :outlined="action !== 'RESOLVE' || current.value.proposedResolution == null"
          :severity="action === 'DELETE' ? 'danger' : undefined"
          @click="openAction = action"
        />
      </div>

      <IncidentSignals
        :incident="current.value"
        @detach="detach"
      />

      <section
        v-if="(current.value.issues ?? []).length > 0"
        class="flex flex-col gap-1 text-sm"
      >
        <h2 class="font-semibold">Issues</h2>
        <span
          v-for="issue in current.value.issues"
          :key="issue.issueKey"
        >
          <a
            :href="issue.url"
            target="_blank"
            class="underline"
            >{{ issue.issueKey }}</a
          >
          {{ issue.role.toLowerCase() }}<template v-if="issue.state"> · {{ issue.state }}</template>
        </span>
      </section>

      <section
        v-if="(current.value.evidence ?? []).length > 0"
        class="flex flex-col gap-1 text-sm"
      >
        <h2 class="font-semibold">Evidence</h2>
        <span
          v-for="item in current.value.evidence"
          :key="item.id"
        >
          <span class="font-medium">{{
            item.record.commit ? `${item.record.commit.role.toLowerCase()} ${item.record.commit.sha.slice(0, 10)}` : item.record.kind.toLowerCase()
          }}</span>
          — {{ item.record.basis }} · {{ item.actor }}, {{ item.at.slice(0, 16).replace("T", " ") }}
        </span>
      </section>

      <section
        v-if="(current.value.investigations ?? []).length > 0"
        class="flex flex-col gap-1 text-sm"
      >
        <h2 class="font-semibold">Investigations</h2>
        <a
          v-for="investigation in current.value.investigations"
          :key="investigation.id"
          :href="investigation.url"
          target="_blank"
          class="underline"
          >{{ investigation.id }} · {{ investigation.state }}<template v-if="investigation.result"> · {{ investigation.result }}</template></a
        >
      </section>

      <section class="flex flex-col gap-1 text-sm">
        <h2 class="font-semibold">History</h2>
        <span
          v-for="item in history"
          :key="item.id"
        >
          <span class="text-gray-500">{{ item.at.slice(0, 16).replace("T", " ") }}</span>
          {{ item.actor }} · <span class="font-medium">{{ item.action.toLowerCase().replaceAll("_", " ") }}</span>
          <template v-if="item.reason"> — {{ item.reason }}</template>
        </span>
      </section>

      <IncidentActionDialog
        v-if="openAction"
        :visible="true"
        :action="openAction"
        :incident="current.value"
        :etag="current.etag"
        @update:visible="(shown) => !shown && (openAction = null)"
        @done="applied"
        @deleted="router.push(INCIDENTS_ROUTE)"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from "vue"
import { useRouter } from "vue-router"
import { ACTION_LABELS, IncidentAction, offeredActions } from "./incidentActions"
import { Activity, errorText, Incident, IncidentsClient, INCIDENTS_ROUTE, Versioned } from "./incidentsApi"
import IncidentActionDialog from "./IncidentActionDialog.vue"
import IncidentBadge from "./IncidentBadge.vue"
import IncidentSignals from "./IncidentSignals.vue"

const { incidentKey } = defineProps<{ incidentKey: string }>()

const router = useRouter()
const client = new IncidentsClient()
const current = ref<Versioned<Incident> | null>(null)
const history = ref<Activity[]>([])
const error = ref<string | null>(null)
const openAction = ref<IncidentAction | null>(null)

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
  const reason = globalThis.prompt("Why does this signal not belong to the incident?")
  if (!reason || current.value == null) return
  try {
    await applied(await client.write(incidentKey, `/signals/${encodeURIComponent(linkId)}/detach`, { reason }, current.value.etag))
  } catch (e) {
    error.value = errorText(e)
  }
}

watch(() => incidentKey, load, { immediate: true })
</script>
