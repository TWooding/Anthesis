# User Module (`user`)

The User module manages user accounts across different operating systems. It can create, modify, and delete user accounts with various attributes.

## Configuration

```yaml
- name: create-user
  module: user
  config:
    name: johndoe                      # Required: Username
    state: present                     # Optional: present, absent (default: present)
    uid: 1001                          # Optional: User ID
    gid: 1001                          # Optional: Primary group ID
    group: developers                  # Optional: Primary group name
    groups:                            # Optional: Supplementary groups
      - docker
      - sudo
    append: true                       # Optional: Append to groups (default: false)
    comment: "John Doe - Developer"    # Optional: User comment/GECOS field
    home: /home/johndoe                # Optional: Home directory path
    create_home: true                  # Optional: Create home directory
    shell: /bin/bash                   # Optional: Login shell
    password: "$6$..."                 # Optional: Encrypted password hash
    system: false                      # Optional: Create system user
    expires: 1735689600                # Optional: Account expiration (epoch)
    remove: true                       # Optional: Remove home on delete
    force: false                       # Optional: Force operations
    move_home: false                   # Optional: Move home directory
```

## States

- `present`: Ensure user exists (create or modify)
- `absent`: Ensure user does not exist (delete)

## Notes on behavior

- Default state is `present` when omitted in module config.
- User identity is determined by `name` and optional `uid`/`gid` updates.
- `groups` with `append: true` will add supplementary groups; `append: false` may replace existing supplementary groups.
- `required` fields: `name`.

## Platform Support

- **Linux/Unix**: Full support using `useradd`, `usermod`, `userdel`
- **Windows**: Basic support using `net user` commands
- **Remote Execution**: Full SSH support for remote user management

## Examples

### Create a Basic User

```yaml
- name: create-developer
  module: user
  config:
    name: johndoe
    state: present
    comment: "John Doe - Developer"
    shell: /bin/bash
    create_home: true
```

### Create User with Specific UID/GID

```yaml
- name: create-service-user
  module: user
  config:
    name: appuser
    state: present
    uid: 5000
    gid: 5000
    home: /opt/app
    shell: /bin/sh
    system: true
    create_home: true
```

### Add User to Groups

```yaml
- name: add-user-to-groups
  module: user
  config:
    name: johndoe
    state: present
    groups:
      - docker
      - sudo
      - developers
    append: true  # Keep existing groups
```

### Create User with Encrypted Password

```yaml
# Generate password hash:
# mkpasswd -m sha-512
# or: python -c 'import crypt; print(crypt.crypt("password", crypt.mksalt(crypt.METHOD_SHA512)))'

- name: create-user-with-password
  module: user
  config:
    name: webapp
    state: present
    password: "$6$rounds=656000$..."
    create_home: true
    shell: /bin/bash
```

### Modify Existing User

```yaml
- name: update-user-shell
  module: user
  config:
    name: johndoe
    state: present
    shell: /bin/zsh
    home: /home/johndoe
    move_home: true  # Move existing home to new location
```

### Remove User Account

```yaml
- name: remove-user
  module: user
  config:
    name: olduser
    state: absent
    remove: true  # Also remove home directory
    force: true   # Force removal even if user is logged in
```

### Create System User for Application

```yaml
- name: create-app-user
  module: user
  config:
    name: myapp
    state: present
    system: true
    home: /opt/myapp
    shell: /bin/false
    create_home: true
    comment: "My Application Service User"
```

## Security Considerations

Please refer to the [Security Considerations](../security.md#user-module-security-considerations) documentation.

## Return Values

The user module returns:

- `changed`: Boolean indicating if changes were made
- `user`: The username that was managed
- `state`: The desired state (present/absent)
- `host`: The target host ID

## Error Handling

The module handles various error conditions:

- **Permission denied**: Insufficient privileges to manage users
- **User already exists**: When creating a user that already exists (skips)
- **User not found**: When modifying/deleting non-existent user (skips)
- **Invalid parameters**: UID conflicts, invalid shell paths, etc.
