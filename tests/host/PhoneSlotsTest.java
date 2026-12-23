// SPDX-License-Identifier: GPL-3.0-or-later
package dev.idroid.ios18v11;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.charset.StandardCharsets;
import java.util.Comparator;

public final class PhoneSlotsTest {
    private static void write(Path path, String data) throws IOException {
        Files.createDirectories(path.getParent());
        Files.write(path, data.getBytes(StandardCharsets.UTF_8));
    }

    private static void install(Path root, String build) throws IOException {
        write(root.resolve("sbin/launchd"), build);
        write(root.resolve("System/Library/CoreServices/SystemVersion.plist"), "<string>" + build + "</string>");
    }

    private static void check(boolean ok) {
        if (!ok) throw new AssertionError();
    }

    public static void main(String[] args) throws Exception {
        Path home = Files.createTempDirectory("phone-slots");
        try {
            PhoneSlots slots = new PhoneSlots(home.toFile());
            install(home.resolve("root"), "22H401");
            install(home.resolve("root-18.7.2"), "22H124");
            write(home.resolve("firmware/new"), "new");
            write(home.resolve("firmware-18.7.2/old"), "old");
            write(home.resolve("pending-shares/a"), "a");
            slots.select("18.7.2");
            check(slots.current().equals("18.7.2") && Files.exists(home.resolve("firmware/old")));
            check(!Files.exists(home.resolve("pending-shares")));
            // Simulate interruption during each of the two rename batches.
            write(home.resolve("ios-parking"), "18.7.13");
            Files.move(home.resolve("root"), home.resolve("root-18.7.2"));
            slots.recover();
            check(slots.current().equals("18.7.13") && Files.exists(home.resolve("pending-shares/a")));
            write(home.resolve("ios-activating"), "18.7.13");
            Files.move(home.resolve("firmware"), home.resolve("firmware-18.7.13"));
            slots.recover();
            check(Files.exists(home.resolve("firmware/new")));
            write(home.resolve("root-18.7.13/conflict"), "preserve");
            try { slots.select("18.7.2"); throw new AssertionError(); } catch (IOException expected) { }
            check(Files.exists(home.resolve("root-18.7.13/conflict")));
            Files.delete(home.resolve("root-18.7.13/conflict"));
            Files.delete(home.resolve("root-18.7.13"));
            try { slots.retire("18.7.13", home.resolve("trash").toFile()); throw new AssertionError(); }
            catch (IOException expected) { }
            slots.retire("18.7.2", home.resolve("trash").toFile());
            check(Files.exists(home.resolve("root/sbin/launchd")) && !Files.exists(home.resolve("root-18.7.2")));
            slots.select("18.7.2");
            check(!Files.exists(home.resolve("root")) && slots.current().equals("18.7.2"));
            slots.select("18.7.13");
            check(Files.exists(home.resolve("root/sbin/launchd")));
        } finally {
            try (java.util.stream.Stream<Path> paths = Files.walk(home)) {
                for (Path path : paths.sorted(Comparator.reverseOrder()).toArray(Path[]::new)) Files.delete(path);
            }
        }
    }
}
