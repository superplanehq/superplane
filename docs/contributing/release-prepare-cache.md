# Release prepare caches

Semaphore prepare jobs restore setup caches before they start the development
containers. The jobs still install npm packages, download Go modules, compile
code, and run the release checks. A complete generated API cache skips code
generation. On a miss, the job tries the cached OpenAPI generator image before
it pulls the pinned image.

Only successful `main` jobs store caches. CLI matrix job 3 writes the shared
setup caches. The SuperPlane assets job writes the shared setup caches, and
the SuperPlane ARM64 image job writes the ARM64 npm and generator image caches.
Each image build writes its own BuildKit cache. Release branches can restore
compatible entries.

BuildKit stores final image layers (`mode=min`). Both expensive Runner tool
layers are in the final image. The published Runner v0.7.0 image has 3.27 GB of
unique compressed layer data across AMD64 and ARM64. This is a size estimate
for the cache, not a measurement of a Semaphore transfer. The Runner build
now removes the npm download cache from the browser installation layer.

Before each new cache upload, the job logs its size and checks the free space
in the shared Semaphore cache. If space is insufficient or unknown, the job
skips that upload. Semaphore does not replace existing keys. Cache entries
expire or can be deleted by a maintainer if they are invalid.

## Check after merge

Use the next authorized prepare runs. Do not start a release for this check.

1. Check the `main` logs for successful stores or the reason each store was skipped.
2. On a later Runner prepare, find `CACHED` on both ARM64 tool installation steps.
3. Compare total Runner time, including the cache transfer, with the 44-minute baseline.
4. On a later CLI prepare, check for Go cache hits and `Use cached generated API files`.

If the Runner export does not fit in Semaphore, record the logged size and
available space. Review a separate registry cache before you add registry
credentials or allow the release cache to displace the CI caches.
