import { computed, ref, watch, type Ref } from "vue";

// Client-side pagination for long admin tables. Keeps all rows in memory but
// renders one page at a time; selection columns use Element Plus
// reserve-selection so selections survive page changes.
export function usePagination<T>(source: Ref<T[]>, initialPageSize = 50) {
  const page = ref(1);
  const pageSize = ref(initialPageSize);
  const total = computed(() => source.value.length);
  const pageCount = computed(() => Math.max(1, Math.ceil(total.value / Math.max(1, pageSize.value))));
  const paged = computed(() => {
    const current = Math.min(Math.max(1, page.value), pageCount.value);
    const start = (current - 1) * pageSize.value;
    return source.value.slice(start, start + pageSize.value);
  });
  watch([total, pageSize], () => {
    const max = Math.max(1, Math.ceil(total.value / Math.max(1, pageSize.value)));
    if (page.value > max) page.value = max;
  });
  return { page, pageSize, total, pageCount, paged };
}
