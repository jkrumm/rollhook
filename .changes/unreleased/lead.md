# A deploy waits for your compose up

RollHook can now keep a deploy off your own `docker compose up`: create `.rollhook.lock` beside the compose file and run your command under `flock`. This release also fixes a rollback target that could be pruned and command-line advice that did not match the cause.
