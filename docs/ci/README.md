# Rotating the `odf-aws` OpenShift CI credentials

The `odf-aws` cluster profile remains in use while ODF CI also moves to IBM
Cloud. Use this procedure to replace its AWS access key without recreating the
profile or changing jobs to another cloud.

## Existing configuration

Checked against `openshift/release` on **2026-12-15**, at commit
[`d9829aad8ad1`](https://github.com/openshift/release/commit/d9829aad8ad14f5e3ac76f06bfbb6ed3388c0ee4).
Recheck these mappings before a later rotation:

- **CI cluster profile:** `odf-aws`, with cluster type `aws` and lease type
  `odf-aws-quota-slice`.
- **Bundle / Kubernetes Secret:** `cluster-secrets-odf-aws`.
- **GSM collection:** `cluster-secrets-odf-aws-06-may-2026`.
- **Group inside that collection:** `new`.
- **Owning Rover group:** `odf-devs`.
- **AWS credential field:** `new/--dot--awscred`, confirmed with `sm list` on
  2026-12-15. Recheck the field before each rotation.
  CI consumes it as `$CLUSTER_PROFILE_DIR/.awscred`.
- **Sync target:** namespace `ci` on the `non_app_ci` cluster group, using
  `sync_to_cluster: true`.

The profile name, bundle name, collection name, and secret group serve different
purposes. In particular, use the dated collection name and the group `new` in
the update command. The collection's date is part of its existing name; a key
rotation does not require a new collection.

The checked-in [profile definition][profile], [bundle definition][bundle], and
[Rover ownership configuration][ownership] establish these mappings. The bundle
also supplies centrally managed registry credentials. A replacement AWS key
belongs in the existing AWS field; preserve the other bundle contents.

## 1. Set up access to the Secret Manager CLI

You need membership of the `odf-devs` Rover group, `gcloud`, and a running Podman
or Docker engine. Use a current `openshift/release` checkout so that its
authentication wrapper is up to date. Run these examples in Bash:

```bash
export RELEASE_DIR='/absolute/path/to/openshift/release'
sm() { "$RELEASE_DIR/hack/secret-manager.sh" "$@"; }

# Set this only if using Docker instead of Podman.
# export CONTAINER_ENGINE=docker

sm login
sm list --rover-group=odf-devs
sm list -c cluster-secrets-odf-aws-06-may-2026
sm describe -c cluster-secrets-odf-aws-06-may-2026 new/--dot--awscred
```

Complete the Google Cloud and Red Hat SSO browser sign-ins requested by the
wrapper. `list` and `describe` expose names and metadata, not credential values.
Confirm that the AWS field above exists before continuing. If it is missing,
recheck the current bundle and ask Test Platform to investigate rather than
creating a guessed replacement field.

The [Secret Manager CLI guide][cli] is the current interface for managing CI
secrets. The previous Vault instructions are deprecated. Direct edits to the
synced Kubernetes Secret would be overwritten by CI secret bootstrap.

## 2. Prepare and validate the replacement AWS credentials

Confirm the AWS account and existing CI IAM user with the account owner. The
OpenShift CI profile name `odf-aws` does not identify a local AWS CLI profile or
an IAM user. Rotate the key for the existing CI identity, retaining its required
permissions.

In the AWS IAM console, create a second access key for that user while keeping
the current key active. An IAM user can have at most two access keys; if both
slots are occupied, establish which key can be retired with the account owner
before proceeding. Follow the [AWS key rotation procedure][aws-rotation].

Save the new pair in a private file **outside the repository**, for example
`/absolute/private/path/odf-aws-credentials`, with this content:

```ini
[default]
aws_access_key_id = REPLACE_WITH_NEW_ACCESS_KEY_ID
aws_secret_access_key = REPLACE_WITH_NEW_SECRET_ACCESS_KEY
```

If the new key was downloaded as an AWS IAM CSV, convert its single credential
row into the file above. Set both paths explicitly; the destination must be a
new file in an existing private directory outside the repository. This example
requires Python 3 and creates the file with owner-only read/write permissions:

```bash
export AWS_CREDENTIALS_CSV='/absolute/private/path/downloaded-access-keys.csv'
export AWS_CREDENTIALS_FILE='/absolute/private/path/odf-aws-credentials'
python3 - <<'PY'
import csv
import os

with open(os.environ['AWS_CREDENTIALS_CSV'], newline='', encoding='utf-8-sig') as f:
    rows = list(csv.DictReader(f))
if len(rows) != 1:
    raise SystemExit('Expected exactly one AWS credential row.')
key = rows[0]['Access key ID'].strip()
secret = rows[0]['Secret access key'].strip()
if not key or not secret:
    raise SystemExit('The AWS credential pair is incomplete.')
fd = os.open(os.environ['AWS_CREDENTIALS_FILE'],
             os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, 'w') as f:
    f.write('[default]\naws_access_key_id = ' + key + '\n'
            'aws_secret_access_key = ' + secret + '\n')
PY
```

Use `[default]` inside this file. The name `odf-aws` selects the CI cluster
profile; it is not the section name in `.awscred`. Use restrictive file
permissions, and keep credential values out of shell history, logs, Git, and
PR attachments. Do not enable shell tracing while working with credentials.

```bash
export AWS_CREDENTIALS_FILE='/absolute/private/path/odf-aws-credentials'
chmod 600 "$AWS_CREDENTIALS_FILE"

# Test this file without inheriting an existing access key or session token.
env -u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY \
    -u AWS_SESSION_TOKEN -u AWS_SECURITY_TOKEN \
    -u AWS_PROFILE -u AWS_DEFAULT_PROFILE \
    AWS_SHARED_CREDENTIALS_FILE="$AWS_CREDENTIALS_FILE" \
    AWS_CONFIG_FILE=/dev/null \
    aws --profile default --region us-east-1 sts get-caller-identity
```

Confirm the expected account and IAM identity in the response. This checks
authentication; a successful CI install and cleanup are still required to
validate the permissions the workflow uses.

Before replacing the GSM value, ensure the previous credentials remain
available in approved private storage if a rollback is needed. Secret values
cannot be downloaded through `sm`.

## 3. Update the existing GSM field

Upload the complete credentials file in one update so that its access key ID
and secret access key are replaced together:

```bash
sm update -c cluster-secrets-odf-aws-06-may-2026 \
  new/--dot--awscred \
  --from-file="$AWS_CREDENTIALS_FILE"
```

Use `update` for this existing secret. `.awscred` has a leading dot, encoded as
`--dot--awscred` in GSM. The current bundle includes the entire `new` group, and
the CI tooling decodes the field name when constructing the mounted files.
Replacing it with two unrelated fields such as `aws/access-key-id` and
`aws/secret-access-key` would not provide the file expected by the AWS steps.

If the collection also contains fields that mirror either raw credential value,
update those existing copies as part of the same rotation. Record their names
in the private rotation record; keep all copies consistent.

A value-only rotation needs no PR to `openshift/release`: its profile, bundle,
and ownership are already configured. Configuration or access changes do need
a separate PR there.

## 4. Wait for synchronization and verify CI

This profile uses a synced bundle. Allow **1–2 hours** for propagation and check
the [periodic CI secret bootstrap job][bootstrap] for a successful run that
started after the update and covered the relevant build clusters. A successful
`sm update` alone does not confirm propagation.

This is an internal Prow job, so its history requires OpenShift sign-in to the
internal job viewer; it is hidden from public Prow. Its configured interval is
30 minutes, but that is not a guarantee that all targets have synchronized.

After synchronization, request a fresh AWS CI run on an appropriate
`odf-operator` PR:

```text
/test odf-operator-e2e-aws
```

The current [ODF main CI configuration][odf-ci] selects `cluster_profile:
odf-aws` and workflow `ipi-aws`. Its [generated job][odf-job] defines the test
command above. Verify the profile and rerun command if these change later.

Check that the new run completes cluster installation, ODF tests, and cluster
deprovisioning. Review failures in cleanup as well as in installation; successful
authentication alone does not establish that the workflow can delete its AWS
resources. Record the CI run URL and update time in the team's rotation record.
Correlate the new key's IAM last-used information or CloudTrail activity with
that CI run to confirm that it used the replacement.

Jobs started before propagation may still use the old key. Wait for all such
jobs and their cleanup to finish. If the profile runs on multiple build
clusters, confirm propagation to all relevant targets before retiring the old
key. Also account for any other tools using that same IAM key.

Treat jobs that started during the synchronization window as using the old
profile until verified otherwise. In particular, successful installation and
ODF tests do not prove that the base credential was replaced: the AWS workflow
can create a separate IAM user and credentials for the installer. Later
console-log gathering and cleanup verification read the base `.awscred` file
directly. Retiring the old base key during that run can therefore break the
post steps even when installation, tests, and cluster destruction all succeed.
Inspect the IAM cleanup log as well: that step can report success after AWS
authentication errors while leaving the per-run installer user, access key,
and policy behind. Recheck those resources with a working credential before
considering cleanup complete.

## 5. Retire the previous key and handle rollback

After synchronization and successful CI validation, review the old key's
last-used information in IAM. Deactivate it first, run CI with the replacement,
and observe for remaining consumers. Delete the old key only after the account
owner is satisfied that it is no longer needed. Follow the team's retention
policy for private credential files.

If the replacement causes failures, keep the old key active or reactivate it.
If restoring the previous CI credential is necessary, upload the securely
retained old credentials file with the same `sm update` command, wait for bundle
propagation, and rerun CI. The CLI has no command to select a previous stored
version. If the old file is unavailable, coordinate with the AWS account owner
and Test Platform to publish a working replacement.

## Troubleshooting

- **Access denied:** verify `odf-devs` membership and the current collection
  ownership mapping. Refresh login if prompted. Personal access does not
  require an updater service account.
- **Wrapper or login errors:** update the release checkout and retry
  `sm login`; confirm the container engine is running and local port 8085 is
  available for the SSO callback.
- **Missing `.awscred` or unchanged behavior:** check the collection, group,
  encoded field name, and bootstrap job before modifying any CI configuration.
- **Authentication works but CI fails:** check the IAM permissions, workflow
  failure, and cleanup result. Keep the previous key available while diagnosing.
- **Tests pass but AWS post steps report invalid credentials:** compare the job
  start time with synchronization and old-key retirement. `AuthFailure` from
  `GetConsoleOutput` or `UnrecognizedClientException` from `GetResources` can
  indicate that a run still holds the retired base key. Check CloudTrail for
  the credential used by that run and the time of key deactivation or deletion.
  After confirming synchronization, start a fresh run. If the old key was
  deleted, it cannot be reactivated; keep the replacement in GSM and verify
  cleanup using the replacement rather than trying to restore the deleted key.
- **Unexpected secret state or synchronization failure:** contact Test Platform
  in `#forum-ocp-testplatform` with metadata and job links, without secret values.

## References

- [Using the Secret Manager CLI][cli]
- [Adding and managing CI secrets][secrets]
- [Cluster profiles and the AWS credentials file][cluster-guide]
- [AWS access key rotation][aws-rotation]
- [CI bundle field decoding][filename-decoding]

[profile]: https://github.com/openshift/release/blob/main/ci-operator/step-registry/cluster-profiles/cluster-profiles-config.yaml
[bundle]: https://github.com/openshift/release/blob/main/core-services/ci-secret-bootstrap/gsm-config.yaml
[ownership]: https://github.com/openshift/release/blob/main/core-services/sync-rover-groups/_config.yaml
[cli]: https://docs.ci.openshift.org/architecture/cli-secret-manager/
[secrets]: https://docs.ci.openshift.org/how-tos/adding-a-new-secret-to-ci-gsm/
[cluster-guide]: https://docs.ci.openshift.org/how-tos/adding-a-cluster-profile/#storing-aws-credentials
[aws-rotation]: https://docs.aws.amazon.com/IAM/latest/UserGuide/id-credentials-access-keys-update.html
[bootstrap]: https://deck-internal.ci.openshift.org/?job=periodic-ci-secret-bootstrap
[odf-ci]: https://github.com/openshift/release/blob/main/ci-operator/config/red-hat-storage/odf-operator/red-hat-storage-odf-operator-main.yaml
[odf-job]: https://github.com/openshift/release/blob/main/ci-operator/jobs/red-hat-storage/odf-operator/red-hat-storage-odf-operator-main-presubmits.yaml
[filename-decoding]: https://github.com/openshift/ci-tools/blob/main/cmd/ci-secret-bootstrap/main.go#L1643
