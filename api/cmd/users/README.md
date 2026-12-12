# User administration command

`users` manages FibreXWatch login accounts directly in PostgreSQL. It is deliberately separate from API startup: starting the application never creates or changes an account automatically.

## Native usage

From the repository root:

```sh
make create-user USERNAME=you ROLE=owner
make create-user USERNAME=friend
make list-users
make reset-password
make reset-password USERNAME=friend
make disable-user USERNAME=friend
```

## Roles

Every account has one role. Roles are ordered, and each includes everything below it:

| Role | Can do |
| --- | --- |
| `viewer` | Read every page and report; mark alerts read; change its own notification preferences. |
| `admin` | Also edit, hide and restore devices; collect now; run router scans; manage maintenance windows, the data plan and the report schedule. |
| `owner` | Also block devices on the router, delete devices forever and export the full backup. |

New accounts are `viewer` unless `--role` is given. Accounts that existed before roles were added were migrated to `owner`. Create the first owner, or change a role, with:

```sh
make create-user USERNAME=friend ROLE=owner
make set-role USERNAME=friend ROLE=admin
```

The API reads the role from PostgreSQL on every request, so a role change applies immediately without signing the user out.

Usernames are prompted for when omitted. Passwords are read from an interactive terminal without echoing and are stored as bcrypt hashes. Passwords are never accepted through command arguments or environment variables.

## Docker usage

The API image also contains the administration binary:

```sh
docker compose run --rm --entrypoint /app/fibrex-users api create --role owner
docker compose run --rm --entrypoint /app/fibrex-users api set-role --username friend --role viewer
docker compose run --rm --entrypoint /app/fibrex-users api list
docker compose run --rm --entrypoint /app/fibrex-users api reset-password
docker compose run --rm --entrypoint /app/fibrex-users api disable --username friend
```

Run migrations first with `docker compose up -d postgres redis` followed by `docker compose run --rm migrate`, or start the full stack once. Creating a user requires an interactive terminal. Resetting a password or disabling an account increments that account's authentication version, immediately invalidating all of its Redis sessions.
