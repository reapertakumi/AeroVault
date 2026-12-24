package app.aerovault;

import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.File;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

/**
 * Files kept on the phone so they open without a connection. Each is a copy
 * of a file on AeroVault, refreshed by OfflineWorker when it changes there.
 */
final class Offline {
    private Offline() {}

    static final class Item {
        String path, name, state;
        long size, mtime; // of the copy on the phone (mtime: unix seconds on the server)
        boolean have;

        File file(Context c) {
            return new File(dir(c, path), name);
        }
    }

    private static SharedPreferences prefs(Context c) {
        return c.getSharedPreferences("offline", Context.MODE_PRIVATE);
    }

    static synchronized List<Item> list(Context c) {
        List<Item> out = new ArrayList<>();
        for (String path : prefs(c).getAll().keySet()) {
            Item it = get(c, path);
            if (it != null) out.add(it);
        }
        Collections.sort(out, (a, b) -> a.name.compareToIgnoreCase(b.name));
        return out;
    }

    static synchronized Item get(Context c, String path) {
        String s = prefs(c).getString(path, null);
        if (s == null) return null;
        try {
            JSONObject o = new JSONObject(s);
            Item it = new Item();
            it.path = path;
            it.name = o.getString("name");
            it.size = o.optLong("size");
            it.mtime = o.optLong("mtime");
            it.have = o.optBoolean("have");
            it.state = o.optString("state");
            return it;
        } catch (JSONException e) {
            return null;
        }
    }

    static synchronized void put(Context c, Item it) {
        try {
            JSONObject o = new JSONObject().put("name", it.name).put("size", it.size).put("mtime", it.mtime)
                    .put("have", it.have).put("state", it.state == null ? "" : it.state);
            prefs(c).edit().putString(it.path, o.toString()).apply();
        } catch (JSONException ignored) {
        }
    }

    /** What the background download found out, unless the file was removed meanwhile. */
    static synchronized void update(Context c, Item it) {
        if (has(c, it.path)) put(c, it);
    }

    static boolean has(Context c, String path) {
        return prefs(c).contains(path);
    }

    /** Adds a file and downloads it now (or as soon as AeroVault can be reached). */
    static void keep(Context c, String path, String name) {
        if (has(c, path)) {
            OfflineWorker.now(c);
            return;
        }
        Item it = new Item();
        it.path = path;
        it.name = Uploader.safeName(name);
        it.state = "Waiting to download";
        put(c, it);
        OfflineWorker.now(c);
    }

    static synchronized void remove(Context c, String path) {
        prefs(c).edit().remove(path).apply();
        File d = dir(c, path);
        File[] l = d.listFiles();
        if (l != null) for (File f : l) f.delete();
        d.delete();
    }

    /** A folder per kept file, so two files of the same name don't clash. */
    static File dir(Context c, String path) {
        return new File(new File(c.getFilesDir(), "offline"), hash(path));
    }

    private static String hash(String s) {
        try {
            byte[] h = MessageDigest.getInstance("SHA-256").digest(s.getBytes(java.nio.charset.StandardCharsets.UTF_8));
            StringBuilder sb = new StringBuilder();
            for (int i = 0; i < 8; i++) sb.append(String.format("%02x", h[i]));
            return sb.toString();
        } catch (Exception e) {
            throw new RuntimeException(e);
        }
    }

    static String parent(String path) {
        int i = path.lastIndexOf('/');
        return i <= 0 ? "/" : path.substring(0, i);
    }

    static String base(String path) {
        return path.substring(path.lastIndexOf('/') + 1);
    }

    static String size(long n) {
        if (n < 1024) return n + " B";
        String[] u = {"KB", "MB", "GB", "TB"};
        double v = n;
        int i = -1;
        while (v >= 1024 && i < u.length - 1) {
            v /= 1024;
            i++;
        }
        return String.format(v < 10 ? "%.1f %s" : "%.0f %s", v, u[i]);
    }

}
