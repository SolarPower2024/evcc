// Custom extension: a request of the energy page to one of the fork's routes for its
// period, see feedInEeg.ts, eegSummary.ts and gridCharge.ts
import api from "@/api";

// The answer of the route, fallback when it has none or cannot be read (onError says so).
export async function loadHistory<T>(
  route: string,
  from: Date,
  to: Date,
  aggregate: string | undefined,
  fallback: T,
  onError?: () => void
): Promise<T> {
  try {
    const { data } = await api.get(route, {
      params: { from: from.toISOString(), to: to.toISOString(), aggregate },
    });
    return data || fallback;
  } catch (e) {
    console.error(`Failed to load ${route}`, e);
    onError?.();
    return fallback;
  }
}
