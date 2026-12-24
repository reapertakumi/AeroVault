package app.aerovault;

import android.content.Context;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.util.HashMap;
import java.util.Map;
import java.util.function.BooleanSupplier;

/** Uploads files to AeroVault from the app (backup, sharing). */
final class Uploader {
    /** The server could not be reached; try again later. */
    static final class Offline extends Exception {
        Offline(Throwable cause) { super(cause); }
    }

    /** The user has to act (signed out, storage full). */
    static final class Stop extends Exception {
        Stop(String msg) { super(msg); }
    }

    /** This one file cannot be uploaded (AeroVault refused it, or the phone can't read it); others can. */
    static final class Skip extends IOException {
        Skip(String msg) { super(msg); }
    }

    /** An answer that will not change by trying the same file again soon. */
    static boolean refused(int code) {
        return code >= 400 && code < 500 && code != 408 && code != 425 && code != 429;
    }

    /** What to tell about a refused file. */
    static Skip skip(int code, String body) {
        String why = "";
        try {
            why = new JSONObject(body).optString("error");
        } catch (org.json.JSONException ignored) { // a proxy in between, not AeroVault
        }
        if (why.isEmpty()) why = code == 413 ? "too large for the connection to AeroVault" : "HTTP " + code;
        return new Skip(why);
    }

    interface Source {
        InputStream open() throws IOException;
    }

    static final String SIGNED_OUT = "You are signed out of AeroVault on this phone. Open the app and sign in again.";
    static final String FULL = "Your AeroVault storage is full. Free some space (or ask the admin for more).";
    private static final long SMALL = 16L << 20; // like the web app: one request up to this size

    private final Context c;
    private final BooleanSupplier stopped;
    private final Map<String, Map<String, Long>> dirs = new HashMap<>();

    Uploader(Context c, BooleanSupplier stopped) {
        this.c = c;
        this.stopped = stopped;
    }

    /** Checks the sign-in still works (and renews the cookie). */
    void signedIn() throws Offline, Stop {
        Net.Resp r;
        try {
            r = Net.json(c, "GET", "/api/me", null);
        } catch (IOException e) {
            throw new Offline(e);
        }
        if (r.code == 401) throw new Stop(SIGNED_OUT);
        if (!r.ok()) throw new Offline(new IOException("HTTP " + r.code));
    }

    /** Names in a folder on the server, with their sizes (cached). */
    Map<String, Long> listing(String dir) throws Offline, Stop, Skip {
        Map<String, Long> m = dirs.get(dir);
        if (m != null) return m;
        m = new HashMap<>();
        try {
            Net.Resp r = Net.json(c, "GET", "/api/files?path=" + Net.enc(dir), null);
            if (r.code == 401) throw new Stop(SIGNED_OUT);
            if (r.ok()) {
                JSONArray a = new JSONObject(r.body).getJSONArray("entries");
                for (int i = 0; i < a.length(); i++) {
                    JSONObject e = a.getJSONObject(i);
                    m.put(e.getString("name").toLowerCase(), e.optBoolean("isDir") ? -1L : e.getLong("size"));
                }
            } else if (refused(r.code) && r.code != 404) {
                throw skip(r.code, r.body);
            } else if (r.code != 404) {
                throw new Offline(new IOException("HTTP " + r.code));
            }
        } catch (Skip e) {
            throw e;
        } catch (IOException e) {
            throw new Offline(e);
        } catch (org.json.JSONException e) {
            throw new Offline(new IOException("unexpected answer"));
        }
        dirs.put(dir, m);
        return m;
    }

    static String safeName(String n) {
        return n.replace('/', '_').replace('\\', '_');
    }

    /**
     * Uploads into dir under name. A file of the same name and size there is
     * taken to be this one; a different one keeps its name and this one
     * becomes "name (2).ext". Returns the path on the server.
     */
    String upload(String dir, String fileName, long size, long mtime, Source src) throws Offline, Stop, IOException {
        return upload(dir, fileName, size, mtime, src, false);
    }

    /** With replace, a file of the same name is replaced instead (a newer version of it). */
    String upload(String dir, String fileName, long size, long mtime, Source src, boolean replace) throws Offline, Stop, IOException {
        Map<String, Long> there = listing(dir);
        String name = safeName(fileName);
        Long have = there.get(name.toLowerCase());
        if (replace) {
            if (have != null && have < 0) throw new Skip("a folder has this name");
            have = null;
        }
        if (have != null && have == size) return dir + "/" + name;
        int dot = name.lastIndexOf('.');
        String base = dot > 0 ? name.substring(0, dot) : name, ext = dot > 0 ? name.substring(dot) : "";
        for (int i = 2; have != null; i++) {
            name = base + " (" + i + ")" + ext;
            have = there.get(name.toLowerCase());
            if (have != null && have == size) return dir + "/" + name;
        }
        String path = dir + "/" + name;
        try {
            if (size <= SMALL) putSmall(src, path, size, mtime, replace);
            else putChunked(src, path, size, mtime, replace);
        } catch (java.io.FileNotFoundException | Skip e) {
            throw e; // gone from the phone, or only this file fails
        } catch (IOException e) {
            throw new Offline(e);
        }
        there.put(name.toLowerCase(), size);
        return path;
    }

    private void check(HttpURLConnection con, int code) throws IOException, Stop {
        if (code == 401) throw new Stop(SIGNED_OUT);
        if (code == 507) throw new Stop(FULL);
        if (code >= 400) {
            String body = con.getErrorStream() == null ? "" : Net.read(con.getErrorStream());
            if (refused(code)) throw skip(code, body);
            throw new IOException("HTTP " + code + " " + body);
        }
    }

    /** Throws what the server said, if it answered before the connection broke. */
    private void answered(HttpURLConnection con) throws IOException, Stop {
        int code;
        try {
            code = con.getResponseCode();
        } catch (IOException | RuntimeException e) {
            return;
        }
        check(con, code);
    }

    private void putSmall(Source src, String path, long size, long mtime, boolean replace) throws IOException, Stop {
        HttpURLConnection con = Net.open(c, "PUT", "/api/files/content?path=" + Net.enc(path) + "&overwrite=" + (replace ? 1 : 0) + "&mtime=" + mtime);
        try {
            con.setDoOutput(true);
            con.setRequestProperty("Content-Type", "application/octet-stream");
            con.setFixedLengthStreamingMode(size);
            try (InputStream in = src.open(); OutputStream out = con.getOutputStream()) {
                if (in == null) throw new java.io.FileNotFoundException(path);
                copy(in, out, size);
            } catch (Skip | java.io.FileNotFoundException e) {
                throw e;
            } catch (IOException e) {
                answered(con); // a refusal can come before everything is sent
                throw e;
            }
            check(con, con.getResponseCode());
            Net.keepCookies(c, con);
        } finally {
            con.disconnect();
        }
    }

    private void putChunked(Source src, String path, long size, long mtime, boolean replace) throws IOException, Stop {
        String id;
        long chunk;
        try {
            JSONObject req = new JSONObject().put("path", path).put("size", size).put("overwrite", replace);
            Net.Resp r = Net.json(c, "POST", "/api/uploads", req.toString());
            if (r.code == 401) throw new Stop(SIGNED_OUT);
            if (r.code == 507) throw new Stop(FULL);
            if (refused(r.code)) throw skip(r.code, r.body);
            if (!r.ok()) throw new IOException("HTTP " + r.code + " " + r.body);
            JSONObject o = new JSONObject(r.body);
            id = o.getString("id");
            chunk = o.getLong("chunkSize");
        } catch (org.json.JSONException e) {
            throw new IOException(e);
        }
        boolean finished = false;
        try (InputStream in = src.open()) {
            if (in == null) throw new java.io.FileNotFoundException(path);
            for (long off = 0; off < size; off += chunk) {
                if (stopped.getAsBoolean()) throw new IOException("stopped");
                long n = Math.min(chunk, size - off);
                HttpURLConnection con = Net.open(c, "PUT", "/api/uploads/" + Net.enc(id) + "?offset=" + off);
                try {
                    con.setDoOutput(true);
                    con.setRequestProperty("Content-Type", "application/octet-stream");
                    con.setFixedLengthStreamingMode(n);
                    try (OutputStream out = con.getOutputStream()) {
                        copy(in, out, n);
                    } catch (Skip e) {
                        throw e;
                    } catch (IOException e) {
                        answered(con);
                        throw e;
                    }
                    check(con, con.getResponseCode());
                } finally {
                    con.disconnect();
                }
            }
            Net.Resp r = Net.json(c, "POST", "/api/uploads/" + Net.enc(id) + "/finish?overwrite=" + (replace ? 1 : 0) + "&mtime=" + mtime, null);
            if (r.code == 401) throw new Stop(SIGNED_OUT);
            if (r.code == 507) throw new Stop(FULL);
            if (refused(r.code)) throw skip(r.code, r.body);
            if (!r.ok()) throw new IOException("HTTP " + r.code + " " + r.body);
            finished = true;
        } finally {
            if (!finished) {
                try {
                    Net.json(c, "DELETE", "/api/uploads/" + Net.enc(id), null);
                } catch (IOException ignored) {
                }
            }
        }
    }

    /** Copies exactly n bytes. */
    static void copy(InputStream in, OutputStream out, long n) throws IOException {
        byte[] buf = new byte[256 * 1024];
        while (n > 0) {
            int r;
            try {
                r = in.read(buf, 0, (int) Math.min(buf.length, n));
            } catch (IOException e) {
                throw new Skip("the phone can't read it");
            }
            if (r < 0) throw new Skip("it got shorter while uploading");
            out.write(buf, 0, r);
            n -= r;
        }
    }
}
