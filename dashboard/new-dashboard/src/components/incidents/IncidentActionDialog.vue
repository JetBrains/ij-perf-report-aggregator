<template>
  <Dialog
    v-model:visible="visible"
    modal
    :header="ACTION_LABELS[action]"
    :style="{ width: '34rem' }"
  >
    <div class="flex flex-col gap-3 text-sm">
      <template v-if="action === 'ASSIGN'">
        <label>Assignee</label>
        <InputText
          v-model="form.userId"
          placeholder="email"
        />
      </template>

      <template v-if="action === 'EDIT'">
        <label>Title</label>
        <InputText v-model="form.title" />
        <label>Severity</label>
        <Select
          :pt="SELECT_PT"
          v-model="form.severity"
          :options="severityOptions"
          option-label="label"
          option-value="value"
        />
        <label>Owner team</label>
        <InputText v-model="form.ownerTeam" />
      </template>

      <template v-if="action === 'LINK_ISSUE'">
        <label>Issue</label>
        <div class="flex gap-2">
          <InputText
            v-model="form.issueKey"
            placeholder="IJPL-123"
            class="flex-1 font-mono"
          />
          <Select
            :pt="SELECT_PT"
            v-model="form.issueRole"
            :options="['PRIMARY', 'RELATED']"
            class="w-36"
          />
        </div>
      </template>

      <template v-if="action === 'FIX'">
        <SelectButton
          v-model="form.evidenceKind"
          :options="fixOptions"
          option-label="label"
          option-value="value"
          :allow-empty="false"
        />
      </template>
      <template v-if="action === 'CAUSE' || action === 'FIX'">
        <label>{{ action === "CAUSE" ? "Suspected commit" : "Commit" }}</label>
        <div class="grid grid-cols-[7rem_minmax(0,1fr)] gap-2">
          <InputText
            v-model="form.repo"
            placeholder="repository"
          />
          <InputText
            v-model="form.sha"
            placeholder="full 40-character SHA"
            class="font-mono"
          />
        </div>
      </template>
      <template v-if="action === 'CAUSE' || action === 'FIX' || action === 'NOTE'">
        <label>Pull request or link (optional)</label>
        <InputText
          v-model="form.sourceUrl"
          placeholder="https://…"
        />
      </template>

      <template v-if="action === 'RESOLVE'">
        <label>Resolution</label>
        <Select
          :pt="SELECT_PT"
          v-model="form.resolution"
          :options="resolutionOptions"
          option-label="label"
          option-value="value"
        />
        <span v-if="incident.proposedResolution">Detective proposes {{ RESOLUTION_LABELS[incident.proposedResolution] }}.</span>
        <template v-if="form.resolution === 'DUPLICATE'">
          <label>Duplicate of</label>
          <InputText
            v-model="form.duplicateOf"
            placeholder="QI-3"
            class="font-mono"
          />
        </template>
        <template v-if="form.resolution === 'ACCEPTED_RISK'">
          <label>Review on</label>
          <InputText
            v-model="form.reviewAt"
            type="date"
          />
        </template>
      </template>

      <template v-if="needsText">
        <label>{{ TEXT_LABELS[action] ?? "Reason" }}</label>
        <Textarea
          v-model="form.reason"
          rows="3"
          auto-resize
        />
      </template>

      <span
        v-if="action === 'DELETE'"
        class="text-xs"
      >
        The incident disappears from the queue, the charts and the search, and its points are free to join another incident. Detective keeps its history.
      </span>

      <span
        v-if="action === 'REQUEST_VERIFICATION'"
        class="text-xs"
      >
        Detective then reads the runs of every required series after now and passes the check after 3 recovered runs in a row.
      </span>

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
        <Button
          :label="ACTION_LABELS[action]"
          :loading="busy"
          @click="submit"
        />
      </div>
    </div>
  </Dialog>
</template>

<script setup lang="ts">
import { computed, ref } from "vue"
import { SELECT_PT } from "./selectPassThrough"
import { ACTION_LABELS, actionRequest, emptyForm, IncidentAction } from "./incidentActions"
import { errorText, Incident, IncidentsClient, RESOLUTION_LABELS, SEVERITY_LABELS, Versioned } from "./incidentsApi"

const { action, incident, etag } = defineProps<{ action: IncidentAction; incident: Incident; etag: string }>()
const visible = defineModel<boolean>("visible", { required: true })
const emit = defineEmits<{ done: [result: Versioned<Incident>]; deleted: [] }>()

const client = new IncidentsClient()
const form = ref(emptyForm(incident))
const busy = ref(false)
const error = ref<string | null>(null)
const needsText = computed(() => action !== "INVESTIGATE")
const severityOptions = Object.entries(SEVERITY_LABELS).map(([value, label]) => ({ value, label }))
const resolutionOptions = Object.entries(RESOLUTION_LABELS).map(([value, label]) => ({ value, label }))
const fixOptions = [
  { label: "A fix", value: "FIX" },
  { label: "A revert", value: "REVERT" },
]
const TEXT_LABELS: Partial<Record<IncidentAction, string>> = {
  CAUSE: "Why it is suspected",
  FIX: "What it fixes",
  NOTE: "Note",
  DELETE: "Why it should go",
}

async function submit() {
  const request = actionRequest(action, form.value, incident)
  if ("missing" in request) {
    error.value = request.missing
    return
  }
  busy.value = true
  error.value = null
  try {
    if (action === "DELETE") {
      await client.deleteIncident(incident.summary.key, form.value.reason.trim(), etag)
      emit("deleted")
    } else {
      emit("done", await client.write(incident.summary.key, request.path, request.body, etag))
    }
    visible.value = false
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>
