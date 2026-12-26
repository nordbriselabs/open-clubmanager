---
routes:
  - /login
  - /forgot-password
  - /reset-password
  - /profile
---

# Login & password

![Login page](../assets/screenshots/login.png){ .screenshot }

Log in with the email address and password you set during [setup](einrichtung.md) or received from your administrator.

You stay logged in while the program is open, also when the page is reloaded. If the program is not used for more than 12 hours, or your password or role changes, the session ends: the login page shows "Your session has expired", and after logging in again you return to the page you were on. To log out, click your account at the bottom left of the sidebar → **Logout**.

## Changing your password

You change your own password on your profile page:

![Profile page with the form to change the password](../assets/screenshots/profile.png){ .screenshot }

1. Click your account at the bottom left of the sidebar → **Profile**.
2. Under **Change Password**, enter your **current password**. This applies to every role, administrators included.
3. Enter the **new password** twice and click **Change Password**.

The new password must be at least 8 characters long. After the change you stay logged in on this device; all other sessions of your account end.

If you enter the current password wrongly several times, your account is locked for a short time, just like at login. Wait a moment and try again.

!!! warning "Collaboration: your password protects the device key"
    When [collaboration](../zusammenarbeit/index.md) is turned on, your password also protects this device's key. Remember it well. When you change your password on the profile page, the device key is protected with the new password automatically. A **reset** through "Forgot password?" can do this only while the key [is still open](#zurucksetzen-zusammenarbeit).

    Rarely, the new password cannot be stored after the device key has already been switched, and the key cannot be switched back. The profile page then reports that the password was not changed, but the device key is already protected with the new password. You still log in with the old password. Change the password again right away to **the same new password**; afterwards your login and the device key match again.

    **If this computer is in the device list more than once**, for example after joining a second time, the keys of its earlier entries are switched as well if your old password protects them. If this fails for one of them, your new password is valid all the same, and the profile page tells you. Then synchronize completely and have a board device [remove](../zusammenarbeit/personen-geraete.md#removing-a-device) the old entry.

### Does somebody know your old password? { #altes-passwort-bekannt }

When collaboration is turned on, changing or resetting the password is then not always enough. **Older copies** of the key file, for example in a backup of the computer, can still be opened with the password of that time. After a reset this also applies to the keys of earlier entries of this computer: they can only be switched with the old password.

If somebody could have such a file **and** the old password, only removing the entry of this device and adding it again helps for sure:

1. Synchronize completely, so that all your changes are sent.
2. Have another board device [remove](../zusammenarbeit/personen-geraete.md#removing-a-device) the entry, and earlier entries of this computer too.
3. [Join the club again](../zusammenarbeit/beitreten.md).

The person can still read data that was in the shared folder before the removal if they had access to the folder.

## Forgot password

**Forgot password?** sends you a reset link by email. This only works if email sending (SMTP) is configured for Open ClubManager, which is usually **not** the case in a normal desktop installation.

The link is valid for one hour and works only once; requesting a new one invalidates the old one. After the reset, all existing sessions of the account are signed out.

### Resetting when you collaborate { #zurucksetzen-zusammenarbeit }

If your old password protects the device key, it matters whether the key is open:

- **Open:** you have logged in since the app was last started. After the reset, your new password protects the key. So do not close the app before you have reset the password.
- **Locked:** the new password works for logging in, but does not open the key. The club data can then not be changed on this computer, and nothing is synchronised. Keep the old password in case it turns up again: only it can open the key.

If something is wrong with the key, the page says so after the reset. Then log in and check the state under **Collaboration**. If the page tells you **not to close the app**, the key is still open but could not be saved with the new password. Check whether the disk is full or write-protected, request a new link and reset the password again.

### Without email sending

Without email sending:

- **You are not the only administrator:** ask another administrator to delete your user account in [user management](../funktionen/benutzer.md) and create it again. If you use collaboration, read the note below first.
- **You are the only administrator:** restore a [backup](../funktionen/einstellungen.md#backup) whose password you still know, or ask the [community](https://github.com/nordbriselabs/open-clubmanager/issues) for help.

!!! warning "Collaboration: do not close the app before you delete the account"
    If the forgotten password protects the device key, the key is locked after the next start of the app. Then the club data can no longer be changed on this computer, and changes not sent yet never reach the others. If you have logged in since the app was last started, the key is still open: keep the app running. The other administrator takes over the key when deleting your account. How this works, and what helps if the key is already locked, is described in [Deleting a user when you collaborate](../funktionen/benutzer.md#benutzer-loschen-zusammenarbeit).
