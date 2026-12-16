<template>
  <span class="inline-flex items-center gap-1.5 flex-wrap">
    <router-link
      :to="incidentLink(incidentKey)"
      class="font-semibold text-primary dark:text-primary-dark hover:underline"
    >
      {{ incidentKey }}
    </router-link>
    <span
      class="rounded px-1.5 py-0.5 text-xs font-medium"
      :class="statusClass({ status, health })"
    >
      {{ label }}
    </span>
    <span
      v-if="severity && severity !== 'UNRATED'"
      class="rounded border border-gray-300 dark:border-gray-600 px-1.5 py-0.5 text-xs"
    >
      {{ SEVERITY_LABELS[severity] }}
    </span>
  </span>
</template>

<script setup lang="ts">
import { computed } from "vue"
import { Health, HEALTH_LABELS, incidentLink, IncidentStatus, Resolution, RESOLUTION_LABELS, Severity, SEVERITY_LABELS, STATUS_LABELS, statusClass } from "./incidentsApi"

const { incidentKey, status, health, severity, resolution } = defineProps<{
  incidentKey: string
  status: IncidentStatus
  health: Health
  severity?: Severity
  resolution?: Resolution
}>()

const label = computed(() => {
  if (status === "RESOLVED") return resolution ? `Resolved · ${RESOLUTION_LABELS[resolution]}` : STATUS_LABELS[status]
  if (status === "VERIFYING" || health === "RECOVERED") return `${STATUS_LABELS[status]} · ${HEALTH_LABELS[health]}`
  return STATUS_LABELS[status]
})
</script>
