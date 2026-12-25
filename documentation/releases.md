# Releases

Pademelon has two release channels. `main` is the nightly channel. It gets each change first. `stable` is the stable channel. It gets a change only after you test it on nightly.

There is one repository. The two channels are two branches in it.

## Image tags

Use the tag in the `image:` line of your compose file.

| Image tag | What you get | Changes when |
|---|---|---|
| `latest`, `stable` | The newest stable release. | You make a release. |
| `1.2` | The newest `1.2.x` release. It gets fixes, but no new features. | You make a `1.2.x` release. |
| `1.2.3` | Exactly release 1.2.3. | Never. |
| `nightly` | The newest commit on `main`. It is not tested. | Each push to `main`. |
| `sha-abc1234` | Exactly one commit. | Never. |

`pademelon -version` and the first line of the log show the version. A release shows `v1.2.3`. A nightly build shows `nightly-abc1234`, with the commit.

## How it works

Git keeps the history of the project as a line of commits. Each commit is a saved state of all of the files.

A branch is a pointer to one commit. It is not a copy of the code. `main` points to the newest commit. `stable` points to the last commit that you released.

A tag is a permanent name for one commit. The tag `v1.0.1` always points to the same commit. A branch moves, but a tag does not.

### Daily work

Daily work does not change. Commit and push to `main`. Each push builds a new `nightly` image. The `stable` branch does not move, so the users of `latest` and `stable` do not get the change.

### A release

A release moves the `stable` pointer to the commit of `main`. A release makes no commit and changes no files. The commits on `main` already hold the changes.

Before the release, `main` has five tested fixes that `stable` does not have:

```
commits:  A ── B ── C ── 1 ── 2 ── 3 ── 4 ── 5
                    ▲                        ▲
                 stable                     main
```

After the release, `stable` points to the same commit as `main`:

```
commits:  A ── B ── C ── 1 ── 2 ── 3 ── 4 ── 5
                                             ▲
                                       main, stable
```

Then the tag `v1.0.1` gives that commit a permanent name. The CI sees the tag, and builds and publishes the release.

CAUTION: A release includes all of the commits on `main`, not only the commits that you tested. Do not release a commit that you did not test on nightly.

## Choose the version number

A version has three numbers: `MAJOR.MINOR.PATCH`, for example `1.4.2`.

| The release has | Change | Example |
|---|---|---|
| Only bug fixes | Add 1 to PATCH. | `1.0.0` to `1.0.1` |
| A new feature | Add 1 to MINOR. Set PATCH to 0. | `1.0.1` to `1.1.0` |
| A change that breaks an existing setup, for example a renamed setting | Add 1 to MAJOR. Set MINOR and PATCH to 0. | `1.1.0` to `2.0.0` |

To see the last release, run `git describe --tags --abbrev=0 stable`.

## Tell users about a breaking change

Do these things before a release that breaks an existing setup:

- Start the `CHANGELOG.md` section of the version with the upgrade notes. Use full URLs for links, because the release page breaks relative links.
- Change the text of the notice in `internal/web/index.html` and the `upgrade.*` keys of the translations.
- Change `UPGRADE_NOTICE` in `internal/web/index.html`. Each browser then shows the notice again.
- Change the notice in the start log in `cmd/pademelon/main.go`.

## Make a release

Do these steps in the folder of the repository.

1. Make sure that the `nightly` image works on your NAS.
2. Optional: update `CHANGELOG.md` on `main`. Move the notes from `Unreleased` to a new section for the version, for example `## [1.0.1]`. Commit and push the change to `main`.
3. Go to the stable branch:

   ```shell
   git switch stable
   ```

4. Move `stable` to the commit of `main`. `--ff-only` stops the command if `stable` has a commit that `main` does not have. Then nothing changes.

   ```shell
   git merge --ff-only main
   ```

5. Give the commit its version tag. Use your version number.

   ```shell
   git tag -a v1.0.1 -m "v1.0.1"
   ```

6. Send the branch and the tag to GitHub:

   ```shell
   git push origin stable v1.0.1
   ```

7. Go back to `main` for daily work:

   ```shell
   git switch main
   ```

The CI then does the rest:

- It makes sure that the tag is on `stable`. If not, it stops.
- It publishes the image with the tags `1.0.1`, `1.0`, `stable` and `latest`.
- It makes a GitHub release. The notes are the `CHANGELOG.md` section of the version. If there is no section, the notes are the list of commits since the last release.

Watch the CI on the **Actions** tab of the GitHub repository.

## Make a hotfix

Use a hotfix if a stable release has a bad bug, and `main` has work that is not ready to release.

1. Go to the stable branch:

   ```shell
   git switch stable
   ```

2. Fix the bug, and commit the fix on `stable`.
3. Test the fix. Push `stable` to run the tests in the CI. A push to `stable` publishes no image.

   ```shell
   git push origin stable
   ```

4. Tag and push the hotfix release. Add 1 to PATCH.

   ```shell
   git tag -a v1.0.2 -m "v1.0.2"
   git push origin v1.0.2
   ```

5. Copy the fix to `main`, so that the next release keeps it:

   ```shell
   git switch main
   git merge stable
   git push origin main
   ```

## Release candidates

To test a release on other machines before you release it, use a release candidate. Tag a commit on any branch with `-rc.N` after the version:

```shell
git tag -a v1.1.0-rc.1 -m "v1.1.0-rc.1"
git push origin v1.1.0-rc.1
```

The CI publishes only the image tag `1.1.0-rc.1`, and makes a GitHub pre-release. `latest`, `stable` and `1.1` do not change.

## If a step goes wrong

- `git merge --ff-only main` says "Not possible to fast-forward": `stable` has a commit that `main` does not have, usually a hotfix. Do step 5 of the hotfix procedure, then try again.
- You tagged the wrong commit, and you did not push the tag: delete the tag with `git tag -d v1.0.1`, then tag again.
- You pushed a wrong tag: do not move it. Users can already have the image. Make a new release with the next PATCH number.
- The CI says "tag is not on the stable branch": you pushed the tag before `stable`. Push `stable` (`git push origin stable`). Then run the failed job again on the **Actions** tab.

## Protect the branches in GitHub

Do this one time, in the GitHub settings of the repository (**Settings > Rules > Rulesets**):

1. Add a branch ruleset for `stable`. Block force pushes and deletion. Do not require a status check: then GitHub refuses the push of a hotfix commit, because the CI did not test it yet.
2. Add a tag ruleset for `v*`. Block deletion and updates.
