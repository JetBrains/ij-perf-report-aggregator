<template>
  <div
    v-if="available && point"
    class="flex flex-col gap-2 pt-3 border-t border-gray-200 dark:border-gray-700"
  >
    <div class="flex items-center justify-between gap-2">
      <span class="flex gap-1.5 items-center font-medium text-gray-700 dark:text-gray-200">
        <FireIcon class="w-4 h-4" />
        Incidents
      </span>
      <Button
        size="small"
        outlined
        label="Add to incident"
        @click="showDialog = true"
      />
    </div>
    <span
      v-if="loading"
      class="text-sm"
      >Loading…</span
    >
    <span
      v-else-if="error"
      class="text-sm text-red-600 dark:text-red-400"
      >{{ error }}</span
    >
    <span
      v-else-if="rows.length === 0"
      class="text-sm"
      >No incident at this point.</span
    >
    <ul
      v-else
      class="flex flex-col gap-1.5"
    >
      <li
        v-for="row in rows"
        :key="row.key"
        class="flex items-start justify-between gap-2"
      >
        <span class="flex flex-col gap-0.5">
          <IncidentBadge
            :incident-key="row.key"
            :status="row.status"
            :health="row.health"
            :severity="row.severity"
            :resolution="row.resolution"
          />
          <span class="text-xs">{{ row.note }}</span>
        </span>
        <Button
          v-if="row.status !== 'RESOLVED'"
          v-tooltip.left="`Remove this point from ${row.key}`"
          icon="pi pi-times"
          size="small"
          text
          severity="secondary"
          @click="removing = row.key"
        />
      </li>
    </ul>
    <RemoveFromIncidentDialog
      v-if="removing && point"
      :visible="true"
      :incident-key="removing"
      :point="point"
      @update:visible="(shown) => !shown && (removing = null)"
      @removed="onLinked"
    />
    <LinkIncidentDialog
      v-if="showDialog && point"
      v-model:visible="showDialog"
      :point="point"
      :owner-team="data?.owner.value ?? null"
      @linked="onLinked"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from "vue"
import type { InfoData } from "../common/sideBar/InfoSidebar"
import { injectOrNull } from "../../shared/injectionKeys"
import { accidentsConfiguratorKey, serverConfiguratorKey } from "../../shared/keys"
import { chartPointOf } from "./chartPoint"
import { errorText, IncidentApiError, IncidentsClient, Marker } from "./incidentsApi"
import { markerRows } from "./markerRows"
import IncidentBadge from "./IncidentBadge.vue"
import LinkIncidentDialog from "./LinkIncidentDialog.vue"
import RemoveFromIncidentDialog from "./RemoveFromIncidentDialog.vue"

const { data } = defineProps<{ data: InfoData | null }>()

const serverConfigurator = injectOrNull(serverConfiguratorKey)
const accidentsConfigurator = injectOrNull(accidentsConfiguratorKey)
const DAY_MS = 24 * 3600 * 1000
const client = new IncidentsClient()
const point = computed(() => chartPointOf(data, serverConfigurator?.db, serverConfigurator?.table, globalThis.location.href))
const available = ref(true)
const loading = ref(false)
const error = ref<string | null>(null)
const markers = ref<Marker[]>([])
const rows = computed(() => markerRows(markers.value, point.value?.buildId))
const showDialog = ref(false)
const removing = ref<string | null>(null)

async function load() {
  const current = point.value
  markers.value = []
  error.value = null
  if (current == null) return
  loading.value = true
  try {
    const observation = await client.point(current)
    // a point's markers are its own run: the observation of its shift or the first recovered run of a check
    const at = new Date(observation.point.run.observedAt).getTime()
    const from = new Date(at - DAY_MS)
    const to = new Date(at + DAY_MS)
    const page = await client.markers([observation.point.series], from.toISOString(), to.toISOString())
    markers.value = page.items
  } catch (e) {
    // the gateway is off (404 on its paths) or the person may not use it: no section at all
    if (e instanceof IncidentApiError && (e.status === 404 || e.status === 401) && e.code !== "not_found") {
      available.value = false
    } else {
      error.value = errorText(e)
    }
  } finally {
    loading.value = false
  }
}

/** A point that joined or left an incident gets or loses its pin on the chart and its row here at once. */
function onLinked() {
  void load()
  void accidentsConfigurator?.reloadIncidentMarkers()
}

watch(
  () => (point.value == null ? null : JSON.stringify({ ...point.value, chartUrl: "" })),
  () => void load(),
  { immediate: true }
)
</script>
