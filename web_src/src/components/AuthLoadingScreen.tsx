export function AuthLoadingScreen() {
  return (
    <div className="flex min-h-screen items-center justify-center bg-gray-50 dark:bg-gray-900">
      <div role="status" className="flex flex-col items-center gap-4">
        <div aria-hidden="true" className="size-8 rounded-full border-b border-blue-600 motion-safe:animate-spin" />
        <p className="text-sm text-gray-500 dark:text-gray-400">Loading...</p>
      </div>
    </div>
  );
}
