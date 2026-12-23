// SPDX-License-Identifier: GPL-3.0-or-later
package dev.idroid.ios18v11;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.widget.Toast;

import java.io.File;
import java.io.IOException;

final class PhoneVersions {
    private static volatile Device selected;
    private static volatile IOException failure;
    static volatile boolean busy;

    static synchronized void initialize(Context c) {
        if (selected != null) return;
        PhoneSlots slots = new PhoneSlots(c.getFilesDir());
        try {
            slots.recover();
            selected = PhoneSlots.LEGACY.equals(slots.current()) ? Device.PHONE_22H124 : Device.PHONE;
            failure = null;
        } catch (IOException e) {
            failure = e;
            android.util.Log.e("iDroid", "Cannot identify the active iOS system", e);
        }
    }

    static boolean blocked() { return busy || failure != null; }

    static Device active(Context c) {
        if (selected == null) initialize(c);
        return selected == null ? Device.PHONE : selected;
    }

    static Device alternate(Context c) {
        return active(c) == Device.PHONE ? Device.PHONE_22H124 : Device.PHONE;
    }

    static String label(Device profile) {
        return "iOS " + profile.version + " (" + profile.build + ")";
    }

    static boolean installed(Context c, Device profile) {
        return new File(c.getFilesDir(), "root-" + profile.version + "/sbin/launchd").exists();
    }

    static String action(Context c, Device target) {
        return c.getString(installed(c, target) ? R.string.ios_switch : R.string.ios_install, label(target));
    }

    static void confirm(Activity a, Device target) {
        Dialogs.builder(a).setTitle(action(a, target))
                .setMessage(R.string.ios_keep)
                .setNegativeButton(android.R.string.cancel, null)
                .setPositiveButton(android.R.string.ok, (dialog, which) -> change(a, target, false))
                .show();
    }

    static void change(Activity a, Device target, boolean delete) {
        if (busy || SettingsActivity.deleting || DownloadService.running() || Installer.busy() || failure != null) {
            Toast.makeText(a, failure != null ? failure.getMessage() : a.getString(Installer.busy()
                    ? Installer.busyMessage() : R.string.settings_device_busy), Toast.LENGTH_LONG).show();
            return;
        }
        busy = true;
        Context c = a.getApplicationContext();
        new Thread(() -> {
            try {
                Installer.between(() -> {
                    synchronized (Kernel.class) {
                        if (Device.current(c) != Device.PHONE || DownloadService.running() || target != alternate(c))
                            throw new IOException(c.getString(R.string.staging_changed));
                        PhoneSlots slots = new PhoneSlots(c.getFilesDir());
                        if (delete) {
                            slots.retire(target.version, Kernel.trash(c));
                        } else {
                            AndroidFolder.stop(Device.PHONE);
                            GuestFiles.cancelAppCryptexBackfill(new File(c.getFilesDir(), "root"));
                            Kernel.offline(c);
                            try {
                                slots.select(target.version);
                            } catch (IOException e) {
                                selected = null;
                                initialize(c);
                                throw e;
                            }
                            selected = target;
                            FirmwareInstall.status.phase = FirmwareInstall.Phase.IDLE;
                            FirmwareDownload.status.phase = FirmwareDownload.Phase.IDLE;
                        }
                    }
                    return null;
                });
                IosFiles.rootsChanged(c);
                if (delete && !Kernel.finishDeleting(c)) throw new IOException(c.getString(R.string.settings_delete_system_failed));
                a.runOnUiThread(() -> {
                    busy = false;
                    if (delete) {
                        a.recreate();
                        return;
                    }
                    Intent open = Kernel.hasFirmware(c) ? new Intent(c, MainActivity.class)
                            : new Intent(c, SetupActivity.class).putExtra(SetupActivity.FIRMWARE_STEP,
                                    a instanceof SettingsActivity || installed(c, alternate(c)));
                    a.startActivity(open.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
                    a.finish();
                });
            } catch (Exception e) {
                android.util.Log.e("iDroid", "iOS version change failed", e);
                a.runOnUiThread(() -> {
                    busy = false;
                    Toast.makeText(c, e.toString(), Toast.LENGTH_LONG).show();
                });
            }
        }, "iOS versions").start();
    }
}
