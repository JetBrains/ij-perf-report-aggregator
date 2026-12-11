<template>
  <DashboardPage
    db-name="perfintDev"
    table="pycharm"
    persistent-id="pycharm_product_dashboard_dev"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    :charts="charts"
    :with-installer="false"
  >
    <section>
      <GroupProjectsChart
        v-for="chart in charts"
        :key="chart.definition.label"
        :label="chart.definition.label"
        :measure="chart.definition.measure"
        :projects="chart.projects"
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import { ChartDefinition, combineCharts } from "../charts/DashboardCharts"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"

const indexingProjects = [
  "django-sources/indexing",
  "empty/indexing",
  "flask/indexing",
  "keras/indexing",
  "mypy/indexing",
  "openstack/indexing",
  "notebooks-case-indexing/indexing",
]

const typingProjects = ["typing/typing/mypy", "typing/typing/nova", "typing/typing/nova_long_typing", "notebooks-case-1/typing/typing", "notebooks-case-2/typing/typing"]

// Only the tests of the "PyCharm Performance Testing" TeamCity project, one or two user-visible measures per scenario.
const chartsDeclaration: ChartDefinition[] = [
  {
    labels: ["Indexing", "Scanning", "UI lagging during indexing"],
    measures: ["indexingTimeWithoutPauses", "scanningTimeWithoutPauses", "lagging_with_threshold_10_during_indexing_total_time"],
    projects: indexingProjects,
  },
  {
    labels: ["First code analysis (file open)"],
    measures: ["firstCodeAnalysis"],
    projects: [
      "django-sources/findUsages/ForeignKey",
      "django-sources/findUsages/Form",
      "django-sources/findUsages/Model",
      "flask/findUsages/Flask",
      "flask/findUsages/request",
      "keras/findUsages/Sequential",
      "mypy/findUsages/Errors",
      "notebooks-case-1/localInspection",
      "notebooks-case-2/localInspection",
    ],
  },
  {
    labels: ["Completion", "Completion: time to show popup (90p)"],
    measures: ["completion", "fus_time_to_show_90p"],
    projects: [
      "edx-platform (Django)/completion/testCompletionInModel/pycharm",
      "edx-platform (Django)/completion/testCompletionInSettings/pycharm",
      "anacondaBasic/completion",
      "nova/completion/typing-with-completion",
    ],
  },
  {
    labels: ["Typing latency (mean)", "UI responsiveness during typing (average AWT delay)"],
    measures: ["typing#latency#mean_value", "test#average_awt_delay"],
    projects: typingProjects,
  },
  {
    labels: ["Code analysis after typing"],
    measures: ["typingCodeAnalyzing"],
    projects: [
      "typing-code-analysis/typing/mypy",
      "typing-code-analysis/typing/nova",
      "typing-code-analysis/typing/nova_long_typing",
      "edx-platform (Django)/typing/testTypingCodeAnalysisAdmin/pycharm",
      "edx-platform (Django)/typing/testTypingCodeAnalysisCourse/pycharm",
      "notebooks-case-1/typing/typing-code-analysis",
      "notebooks-case-2/typing/typing-code-analysis",
    ],
  },
  {
    labels: ["Re-highlighting"],
    measures: ["graved-highlighting"],
    projects: ["re-highlighting/mypy", "re-highlighting/nova", "re-highlighting/pandas"],
  },
  {
    labels: ["Find Usages: first usage", "Find Usages: total"],
    measures: ["findUsages_firstUsage", "findUsages"],
    projects: [
      "django-sources/findUsages/ForeignKey",
      "django-sources/findUsages/Form",
      "django-sources/findUsages/Model",
      "flask/findUsages/Flask",
      "flask/findUsages/request",
      "keras/findUsages/Sequential",
      "mypy/findUsages/Errors",
    ],
  },
  {
    labels: ["Search Everywhere: first elements", "Search Everywhere: total"],
    measures: ["searchEverywhere_first_elements_added", "searchEverywhere"],
    projects: [
      "empty/new-se-go-to-all-with-warmup/class/typingLetterByLetter",
      "flask/new-se-go-to-all-with-warmup/class/typingLetterByLetter",
      "keras/new-se-go-to-all-with-warmup/class/typingLetterByLetter",
      "mypy/new-se-go-to-all-with-warmup/class/typingLetterByLetter",
    ],
  },
  {
    labels: ["Global inspections"],
    measures: ["globalInspections"],
    projects: [
      "django-sources/inspection",
      "flask/inspection",
      "keras/inspection",
      "mypy/inspection",
      "edx-platform (Django)/inspection/testInspection/pycharm",
      "flask/inspection/flask - pycharm",
      "keras/inspection/keras - pycharm",
    ],
  },
  {
    labels: ["Local inspections (notebooks)"],
    measures: ["localInspections"],
    projects: ["notebooks-case-1/localInspection", "notebooks-case-2/localInspection"],
  },
  {
    labels: ["Notebook scroll (average CPU load)"],
    measures: ["scrollEditor#average_cpu_load"],
    projects: ["notebooks-case-1/scrollEditor/scroll", "notebooks-case-2/scrollEditor/scroll"],
  },
  {
    // Resource usage on the heaviest test of each scenario; the same measures exist for every test on the Tests page.
    labels: [
      "Memory: IDE resident size (95p)",
      "Memory: max used heap",
      "GC pauses (total)",
      "Full GC pauses",
      "JVM CPU time",
      "Allocated memory",
      "Write action wait time",
      "EDT dispatch time (total)",
    ],
    measures: [
      "Memory | IDE | RESIDENT SIZE (MB) 95th pctl",
      "totalHeapUsedMax",
      "gcPause",
      "fullGCPause",
      "JVM.totalCpuTimeMs",
      "JVM.totalMegabytesAllocated",
      "writeAction.wait.ms",
      "AWTEventQueue.dispatchTimeTotal",
    ],
    projects: [
      "keras/indexing",
      "openstack/indexing",
      "django-sources/indexing",
      "keras/inspection",
      "typing/typing/nova",
      "nova/completion/typing-with-completion",
      "re-highlighting/pandas",
    ],
  },
]

const charts = combineCharts(chartsDeclaration)
</script>
