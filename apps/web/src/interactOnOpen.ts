/** One-shot flag so a session started by hand from the dashboard opens in Interact mode. */
const INTERACT_ON_OPEN_KEY = "mote.interact-on-open"

/** Marks a session the user just started by hand so its viewer opens in Interact mode. */
export const markInteractOnOpen = (id: string): void => {
  try {
    sessionStorage.setItem(INTERACT_ON_OPEN_KEY, id)
  } catch {
    // Storage blocked: the viewer just opens in View only.
  }
}

/** True once if the current session page was marked by `markInteractOnOpen`. */
export const takeInteractOnOpen = (): boolean => {
  try {
    const id = sessionStorage.getItem(INTERACT_ON_OPEN_KEY)
    if (id === null) return false
    sessionStorage.removeItem(INTERACT_ON_OPEN_KEY)
    return window.location.pathname.endsWith(`/sessions/${id}`)
  } catch {
    return false
  }
}
