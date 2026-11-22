/** Points out of a total: "7/10"; without the total just the points, "340". */
export function formatPoints(points: number, of: number | null): string {
  return of === null ? String(points) : `${points}/${of}`
}
