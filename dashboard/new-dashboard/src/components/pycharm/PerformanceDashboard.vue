<template>
  <DashboardPage
    v-slot="{ averagesConfigurators }"
    db-name="perfintDev"
    table="pycharm"
    persistent-id="pycharm_dashboard"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    :with-installer="false"
  >
    <section class="flex gap-6">
      <div class="flex-1 min-w-0">
        <AggregationChart
          :configurators="averagesConfigurators"
          :aggregated-measure="'completion\_%'"
          :is-like="true"
          :title="'Completion'"
        />
      </div>
      <div class="flex-1 min-w-0">
        <AggregationChart
          :configurators="[...averagesConfigurators, typingOnlyConfigurator]"
          :aggregated-measure="'test#average_awt_delay'"
          :title="'UI responsiveness during typing'"
        />
      </div>
    </section>
    <section>
      <GroupProjectsChart
        label="Completion"
        :measure="['fus_time_to_show_90p']"
        :projects="[
          'edx-platform (Django)/completion/testCompletionInModel/pycharm',
          'edx-platform (Django)/completion/testCompletionInSettings/pycharm',
          'edx-platform (Django)/completion/model',
          'edx-platform (Django)/completion/view',
        ]"
      />
    </section>
    <section>
      <GroupProjectsChart
        label="Indexing"
        :measure="['indexing', 'indexingTimeWithoutPauses']"
        :projects="['django-sources/indexing', 'empty/indexing', 'flask/indexing', 'keras/indexing', 'mypy/indexing', 'notebooks-case-indexing/indexing']"
      />
    </section>
    <section>
      <GroupProjectsChart
        label="Scanning"
        :measure="['scanningTimeWithoutPauses', 'scanning']"
        :projects="['django-sources/indexing', 'empty/indexing', 'flask/indexing', 'keras/indexing', 'mypy/indexing', 'notebooks-case-indexing/indexing']"
      />
    </section>
    <section>
      <GroupProjectsChart
        label="Number Of Indexed Files"
        measure="numberOfIndexedFiles"
        :projects="['django-sources/indexing', 'empty/indexing', 'flask/indexing', 'keras/indexing', 'mypy/indexing', 'notebooks-case-indexing/indexing']"
      />
    </section>
    <section>
      <GroupProjectsChart
        label="Global Inspections"
        measure="globalInspections"
        :projects="['django-sources/inspection', 'flask/inspection', 'keras/inspection', 'mypy/inspection']"
      />
    </section>
    <section>
      <GroupProjectsWithClientChart
        label="First Code Analysis"
        measure="firstCodeAnalysis"
        :projects="[
          'django-sources/findUsages/ForeignKey',
          'django-sources/findUsages/Form',
          'django-sources/findUsages/Model',
          'flask/findUsages/Flask',
          'flask/findUsages/request',
          'keras/findUsages/Sequential',
          'mypy/findUsages/Errors',
          'notebooks-case-1/localInspection',
          'notebooks-case-2/localInspection',
        ]"
      />
    </section>
    <section>
      <GroupProjectsWithClientChart
        label="Find Usages"
        measure="findUsages"
        :projects="[
          'django-sources/findUsages/ForeignKey',
          'django-sources/findUsages/Form',
          'django-sources/findUsages/Model',
          'flask/findUsages/Flask',
          'flask/findUsages/request',
          'keras/findUsages/Sequential',
          'mypy/findUsages/Errors',
        ]"
      />
    </section>
    <section>
      <GroupProjectsWithClientChart
        label="Scroll (average CPU load)"
        measure="scrollEditor#average_cpu_load"
        :projects="['notebooks-case-1/scrollEditor/scroll', 'notebooks-case-2/scrollEditor/scroll']"
      />

      <GroupProjectsWithClientChart
        label="Scroll (maximum AWT delay)"
        measure="scrollEditor#max_awt_delay"
        :projects="['notebooks-case-1/scrollEditor/scroll', 'notebooks-case-2/scrollEditor/scroll']"
      />
    </section>

    <section>
      <GroupProjectsWithClientChart
        label="Typing"
        measure="typing#latency#mean_value"
        :projects="['notebooks-case-1/typing/typing', 'notebooks-case-2/typing/typing']"
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import AggregationChart from "../charts/AggregationChart.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"
import { DataQuery, DataQueryExecutorConfiguration } from "../common/dataQuery"
import GroupProjectsWithClientChart from "../charts/GroupProjectsWithClientChart.vue"

const typingOnlyConfigurator = {
  configureQuery(query: DataQuery, _configuration: DataQueryExecutorConfiguration): boolean {
    query.addFilter({ f: "project", v: "%typing", o: "like" })
    return true
  },
  createObservable() {
    return null
  },
}
</script>
