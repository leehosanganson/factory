# Live GitHub App test

A manual GitHub workflow that publishes one real pull request in a throw-away repository, looks it up and removes it. Nobody has run it yet: [issue #135](https://github.com/leehosanganson/factory/issues/135) tracks the first run.

**It writes to GitHub.** Use a repository that holds nothing else.

## Set up

1. Create a repository in your organization with a name that ends in `-factory-live-sandbox`, with a `main` branch.
2. Create a GitHub App for this test alone, with **Contents: write** and **Pull requests: write** and no more. Install it on that one repository. Do not use a personal token.
3. In the Factory repository, create the environment `github-app-live-sandbox`. Require a reviewer, and allow only `main`.
4. Add to that environment:

   | Kind | Name | Value |
   | --- | --- | --- |
   | Secret | `FACTORY_LIVE_GITHUB_APP_ID` | The App's ID |
   | Secret | `FACTORY_LIVE_GITHUB_PRIVATE_KEY` | The App's private key |
   | Secret | `FACTORY_LIVE_GITHUB_INSTALLATION_ID` | The installation's ID |
   | Variable | `FACTORY_LIVE_GITHUB_OWNER` | The organization |
   | Variable | `FACTORY_LIVE_GITHUB_APPROVED_ORGANIZATION` | The same organization |
   | Variable | `FACTORY_LIVE_GITHUB_REPOSITORY_NAME` | The repository's name |
   | Variable | `FACTORY_LIVE_GITHUB_REPOSITORY` | `owner/name` |
   | Variable | `FACTORY_LIVE_GITHUB_ALLOWED_REPOSITORY` | The same `owner/name` |

   The test stops when the values do not agree.

## Run

1. Open **Actions › GitHub App live provider verification** and choose **Run workflow** on `main`.
2. Turn on `confirm_sandbox`, and approve the environment.
3. The run makes a branch and a pull request, checks the lookup, then closes the pull request and deletes the branch. It deletes the branch only when its commit is still the expected one.

## After the run

Open the repository and check that no pull request and no `factory/job/*` branch is left. A runner that breaks off can skip the cleanup: then close and delete them by hand.

To stop using the test, remove the App's installation, delete its key and delete the environment.

Do not set `FACTORY_LIVE_GITHUB_OPT_IN=true` on your own computer: it turns on writes to GitHub.
