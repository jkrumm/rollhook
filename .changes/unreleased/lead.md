# Pushes load straight into Docker
A docker push to RollHook now loads the image directly into Docker on the host, so deploys no longer pull from a bundled registry and the server image shrinks. The binary is also a command-line client for status, deploys, logs and tokens, and agents get scoped access tokens.
