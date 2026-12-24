# accounts add --shared rotation destroys the catalog check and the build identity's grants

Issue #6658, filed by paulkore on 2026-12-24; its body below is as filed, unchanged.

**Destroys installation resources on a token rotation; `fugaro update` is the workaround, and the printed fix repeats the damage.**

## What happened

Fugaro 0.48.0. A `fugaro update` earlier the same day converged cleanly; its plan updated the catalog check job in place (5 to update, 0 to destroy).

Then a rotation of a shared account's token, outside any checkout:

```
fugaro accounts add <account> --shared
```

The token write landed (the account's secret and the credentials bundle both got a new version, and the policy was published). The converge's `installation` stage then planned:

```
Plan: 0 to add, 4 to change, 14 to destroy.
```

all of it the catalog check and the build identity's grants for it, and applied it with no question. Destroyed before the apply stopped:

- `google_cloud_scheduler_job.catalog_check`
- `google_cloud_run_v2_job_iam_member.catalog_check_invoker`
- `google_project_iam_custom_role.catalog_lease`, `google_project_iam_member.catalog_lease`
- `google_project_iam_member.catalog_check_build_submitter`
- `google_service_account_iam_member.catalog_check_build_identity`
- `google_storage_bucket_iam_member.catalog_check_definitions`, `catalog_check_records`
- `google_storage_bucket_iam_member.build_identity_definitions`, `build_identity_records`, `build_identity_mirror_read`, `build_identity_mirror_create`

It stopped only because the job has deletion protection:

```
Error: cannot destroy job without setting deletion_protection=false and running `terraform apply`
✖ installation (58s)
stopped at installation; fix: fix what the error says and rerun fugaro accounts add: it resumes at installation
```

The service account `google_service_account.catalog_check` was in the plan too.

## Why it matters

- A credential rotation should not touch the catalog check at all. Until the next `fugaro update`, image builds and the nightly catalog check lose their grants.
- The printed fix ("rerun fugaro accounts add") replays the same plan.
- The help says the converge runs "the same stages fugaro update runs", but the two plans differ on the same release, minutes apart.

## Likely cause

`catalogCheckSpec` (`internal/infra/catalogcheck.go`) returns no job when it finds no repository that can build, and `var.catalog_check == null` then zeroes every resource above. The `accounts add` converge probably builds the installation spec without what `update` has at that point (the planned or live project secrets, or the repositories), so the catalog check comes out nil. Not confirmed.

## Expected

The `accounts add` converge plans exactly what `fugaro update` would, or leaves the installation root alone; a converge outside `update` never destroys. A test that a rotation on an installation with a catalog check plans no destroy.

