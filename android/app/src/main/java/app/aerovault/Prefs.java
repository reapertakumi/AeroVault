package app.aerovault;

import android.content.Context;
import android.content.SharedPreferences;

/** Settings kept on the phone. */
final class Prefs {
    private Prefs() {}

    static SharedPreferences get(Context c) {
        return c.getSharedPreferences("aerovault", Context.MODE_PRIVATE);
    }

    /** Server address without a trailing slash, like http://192.168.1.10:8080. */
    static String server(Context c) { return get(c).getString("server", ""); }

    /** SHA-256 of the server's own (self-signed) certificate, once trusted. */
    static String pin(Context c) { return get(c).getString("pin", ""); }

    static boolean backupOn(Context c) { return get(c).getBoolean("backup", false); }
    static String folder(Context c) { return get(c).getString("folder", "/Camera"); }
    static boolean videos(Context c) { return get(c).getBoolean("videos", true); }
    static boolean cameraOnly(Context c) { return get(c).getBoolean("camera", true); }
    static boolean wifiOnly(Context c) { return get(c).getBoolean("wifi", true); }
    static boolean charging(Context c) { return get(c).getBoolean("charging", false); }
    /** Photos added before this (unix seconds) are not backed up. */
    static long since(Context c) { return get(c).getLong("since", 0); }

    /**
     * The phone's photo folders to back up (like DCIM/Camera/ or
     * Pictures/Screenshots/). Null: not chosen yet, so the old "only the
     * camera" switch decides.
     */
    static java.util.Set<String> albums(Context c) {
        java.util.Set<String> s = get(c).getStringSet("albums", null);
        return s == null ? null : new java.util.TreeSet<>(s);
    }

    static void albums(Context c, java.util.Set<String> s) {
        get(c).edit().putStringSet("albums", new java.util.HashSet<>(s)).apply();
    }

    /** Other folders of the phone picked with Android's folder picker (tree URIs). */
    static java.util.Set<String> trees(Context c) {
        return new java.util.TreeSet<>(get(c).getStringSet("trees", java.util.Collections.emptySet()));
    }

    static void trees(Context c, java.util.Set<String> s) {
        get(c).edit().putStringSet("trees", new java.util.HashSet<>(s)).apply();
    }

    static String status(Context c) {
        String s = get(c).getString("status", "");
        // Android ended the app in the middle of a run: nothing is going on
        if (s.startsWith(BackupWorker.BUSY) && !BackupWorker.busy()) return "Paused · goes on by itself when the phone allows it";
        return s;
    }

    static void status(Context c, String s) {
        get(c).edit().putString("status", s).putLong("statusAt", System.currentTimeMillis()).apply();
        Widget.refresh(c);
    }
}
