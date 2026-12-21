# Deploy diagnostics and push tokens

`rollhook why <service>` says why the last deploy failed in one call, and `rollhook doctor` or `rollhook status --check` answer by exit code whether production is fine. Tokens can now expire, and push-scope tokens double as the `docker login` password.
