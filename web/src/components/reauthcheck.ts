/**
 * The options of the re-auth dialog's password check, so that no copy of the
 * password outlives the dialog: send reads it when called, so it is never the
 * mutation's variables, and gcTime 0 drops the mutation (and its function)
 * from react-query's MutationCache as soon as the dialog unmounts.
 */
export function reauthCheck<T>(send: () => Promise<T>) {
  return { mutationFn: send, gcTime: 0 };
}
