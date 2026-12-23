// SPDX-License-Identifier: GPL-3.0-or-later
package dev.idroid.ios18v11;

import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.charset.StandardCharsets;
import java.nio.file.StandardCopyOption;

/** Keep the paths used by the guest stable. Only the inactive system has a suffix. */
final class PhoneSlots {
    static final String LATEST = "18.7.13", LEGACY = "18.7.2";
    static final String[] PARTS = {"root", "firmware", "root.new", "pending-shares",
            "serial.applied", "device-identity.applied", "bundle-stamps", "setup-by-script"};
    private final File home, parking, activating, choice;

    PhoneSlots(File home) {
        this.home = home;
        parking = new File(home, "ios-parking");
        activating = new File(home, "ios-activating");
        choice = new File(home, "ios-version");
    }

    private static String read(File file) throws IOException {
        return new String(Files.readAllBytes(file.toPath()), StandardCharsets.UTF_8).trim();
    }

    private static String checked(String version) throws IOException {
        if (!LATEST.equals(version) && !LEGACY.equals(version)) throw new IOException("Unknown iOS version");
        return version;
    }

    private static String other(String version) {
        return LEGACY.equals(version) ? LATEST : LEGACY;
    }

    private static String installedVersion(File root) throws IOException {
        String plist = read(new File(root, "System/Library/CoreServices/SystemVersion.plist"));
        if (plist.contains("<string>22H401</string>")) return LATEST;
        if (plist.contains("<string>22H124</string>")) return LEGACY;
        throw new IOException("Unsupported iOS build");
    }

    String current() throws IOException {
        File root = new File(home, "root");
        if (root.exists()) return installedVersion(root);
        if (choice.exists()) return checked(read(choice));
        if (new File(home, "firmware/043-81469-025.dmg.aea").exists()) return LEGACY;
        return LATEST;
    }

    private void write(File dest, String version) throws IOException {
        File tmp = new File(home, "ios-version.tmp");
        Files.write(tmp.toPath(), version.getBytes(StandardCharsets.UTF_8));
        Files.move(tmp.toPath(), dest.toPath(), StandardCopyOption.ATOMIC_MOVE);
    }

    private void move(String from, String to) throws IOException {
        for (String part : PARTS) {
            File src = new File(home, part + from), dst = new File(home, part + to);
            if (Files.isSymbolicLink(src.toPath()) || Files.isSymbolicLink(dst.toPath()))
                throw new IOException("Unexpected link: " + part);
            if (src.exists()) Files.move(src.toPath(), dst.toPath());
        }
    }

    // A process death can interrupt either batch of renames. Replay only the unfinished phase.
    void recover() throws IOException {
        if (parking.exists()) {
            String target = checked(read(parking));
            move("", "-" + other(target));
            Files.move(parking.toPath(), activating.toPath());
        }
        if (activating.exists()) {
            String target = checked(read(activating));
            move("-" + target, "");
            write(choice, target);
            Files.delete(activating.toPath());
        }
    }

    void select(String target) throws IOException {
        recover();
        String old = current();
        if (checked(target).equals(old)) return;
        File root = new File(home, "root-" + target);
        if (root.exists() && (!target.equals(installedVersion(root)) || !new File(root, "sbin/launchd").exists()))
            throw new IOException("Incomplete iOS " + target);
        for (String part : PARTS) {
            File saved = new File(home, part + "-" + old);
            if (saved.exists()) throw new IOException("Already exists: " + saved.getName());
            for (String suffix : new String[]{"", "-" + old, "-" + target})
                if (Files.isSymbolicLink(new File(home, part + suffix).toPath()))
                    throw new IOException("Unexpected link: " + part);
        }
        write(parking, target);
        recover();
    }

    void retire(String version, File trash) throws IOException {
        if (checked(version).equals(current())) throw new IOException("Active system");
        File root = new File(home, "root-" + version);
        if (!version.equals(installedVersion(root))) throw new IOException("Unexpected iOS version");
        Files.createDirectories(trash.toPath());
        for (String part : PARTS) {
            File src = new File(home, part + "-" + version);
            if (src.exists()) Files.move(src.toPath(), new File(trash, src.getName() + "-" + System.nanoTime()).toPath());
        }
    }
}
