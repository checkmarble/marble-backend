Review the authorization of the changed code against `.claude/rules/authorization.md`.

1. Take the diff with main (`git diff $(git merge-base HEAD origin/main)`) plus untracked files, and list the handlers, usecases, repositories and workers it touches.
2. For each usecase, list every ID that comes from a body, query, URL or job args: main resource, secondary references, list filters, bulk items, child IDs on nested routes.
3. For each ID, find where the resource is fetched and its organization checked, opening the `enforceSecurity` method to confirm that it does check it. A repository `Get*ById` rarely does.
4. Go through the other bullets of the rule for the same code.
5. Report a checklist: ID, file:line, status (safe, or missing check with the request that exploits it). Include whether a test uses a second organization. Report it in the conversation only: this repository is public.
