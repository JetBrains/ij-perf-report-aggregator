<template>
  <Dialog
    v-model:visible="visible"
    modal
    :header="`Remove this point from ${incidentKey}`"
    :style="{ width: '32rem' }"
  >
    <div class="flex flex-col gap-3 text-sm">
      <span v-if="plan == null && error == null">Loading the incident…</span>
      <template v-else-if="plan?.kind === 'detach'">
        <span>The point stops being part of {{ incidentKey }}; the incident and its other points stay.</span>
      </template>
      <template v-else-if="plan?.kind === 'delete'">
        <span>{{ incidentKey }} was opened from this point, so removing the point deletes the incident.</span>
        <span class="text-xs text-gray-500 dark:text-gray-400">
          It disappears from the queue, the charts and the search, and its points are free to join another incident. Detective keeps its history.
        </span>
      </template>
      <template v-else-if="plan?.kind === 'close'">
        <span>
          {{ incidentKey }} was opened from this point and has evidence, an issue or an investigation, so it cannot be deleted. Close it in its card with a resolution such as "Not
          a defect" instead.
        </span>
      </template>
      <span v-else-if="plan?.kind === 'none'">This point is no longer part of {{ incidentKey }}.</span>

      <template v-if="plan?.kind === 'detach' || plan?.kind === 'delete'">
        <label>Why</label>
        <InputText
          v-model="reason"
          placeholder="e.g. Noise, not a regression"
        />
      </template>

      <div
        v-if="error"
        class="rounded border border-red-200 bg-red-50 p-2 text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-300"
      >
        {{ error }}
      </div>

      <div class="flex justify-end gap-2">
        <Button
          label="Cancel"
          severity="secondary"
          text
          @click="visible = false"
        />
        <router-link
          v-if="plan?.kind === 'close'"
          :to="incidentLink(incidentKey)"
        >
          <Button label="Open the incident" />
        </router-link>
        <Button
          v-if="plan?.kind === 'detach' || plan?.kind === 'delete'"
          :label="plan.kind === 'delete' ? `Delete ${incidentKey}` : 'Remove the point'"
          severity="danger"
          :loading="busy"
          :disabled="reason.trim() === ''"
          @click="remove"
        />
      </div>
    </div>
  </Dialog>
</template>

<script setup lang="ts">
import { onMounted, ref } from "vue"
import { RemovalPlan, removalPlan } from "./incidentActions"
import { ChartPoint, errorText, IncidentsClient, incidentLink } from "./incidentsApi"

const { incidentKey, point } = defineProps<{ incidentKey: string; point: ChartPoint }>()
const visible = defineModel<boolean>("visible", { required: true })
const emit = defineEmits<{ removed: [] }>()

const client = new IncidentsClient()
const plan = ref<RemovalPlan | null>(null)
const etag = ref("")
const reason = ref("")
const busy = ref(false)
const error = ref<string | null>(null)

onMounted(async () => {
  try {
    const { value, etag: version } = await client.get(incidentKey)
    etag.value = version
    plan.value = removalPlan(value, point)
  } catch (e) {
    error.value = errorText(e)
  }
})

async function remove() {
  const current = plan.value
  if (current == null) return
  busy.value = true
  error.value = null
  try {
    if (current.kind === "delete") {
      await client.deleteIncident(incidentKey, reason.value.trim(), etag.value)
    } else if (current.kind === "detach") {
      for (const linkId of current.linkIds) {
        const result = await client.write(incidentKey, `/signals/${encodeURIComponent(linkId)}/detach`, { reason: reason.value.trim() }, etag.value)
        etag.value = result.etag
      }
    }
    emit("removed")
    visible.value = false
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>
