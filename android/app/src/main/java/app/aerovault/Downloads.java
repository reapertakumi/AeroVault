package app.aerovault;

import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Context;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;
import android.webkit.URLUtil;
import android.widget.Toast;

import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URLDecoder;

/** Saves files downloaded from AeroVault to the phone's Downloads folder. */
final class Downloads {
    private Downloads() {}

    static String fileName(String url, String disposition, String mime) {
        if (disposition != null) {
            int i = disposition.indexOf("filename*=UTF-8''");
            if (i >= 0) {
                String v = disposition.substring(i + 17);
                int end = v.indexOf(';');
                if (end >= 0) v = v.substring(0, end);
                try {
                    return URLDecoder.decode(v.trim().replace("+", "%2B"), "UTF-8");
                } catch (Exception ignored) {
                }
            }
        }
        return URLUtil.guessFileName(url, disposition, mime);
    }

    interface Progress {
        /** Told now and then; false stops the download. */
        boolean at(String name, long done, long total);
    }

    /** Downloads one file. Returns false when the connection failed and it is worth another try. */
    static boolean run(Context c, String url, String disposition, String mime, boolean last, Progress progress) {
        String server = Prefs.server(c);
        if (!url.startsWith(server)) {
            toast(c, "Download failed: not from your AeroVault");
            return true;
        }
        String name = fileName(url, disposition, mime);
        ContentResolver cr = c.getContentResolver();
        Uri item = null;
        try {
            HttpURLConnection con = Net.open(c, "GET", url.substring(server.length()));
            try {
                int code = con.getResponseCode();
                if (code != 200) throw new Exception("HTTP " + code);
                String type = con.getContentType();
                ContentValues v = new ContentValues();
                v.put(MediaStore.Downloads.DISPLAY_NAME, name);
                if (type != null) v.put(MediaStore.Downloads.MIME_TYPE, type.split(";")[0]);
                v.put(MediaStore.Downloads.IS_PENDING, 1);
                item = cr.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, v);
                if (item == null) throw new Exception("cannot create the file");
                try (InputStream in = con.getInputStream(); OutputStream out = cr.openOutputStream(item)) {
                    byte[] buf = new byte[256 * 1024];
                    int n;
                    long done = 0, total = con.getContentLengthLong(), told = 0;
                    while ((n = in.read(buf)) > 0) {
                        out.write(buf, 0, n);
                        done += n;
                        if (System.currentTimeMillis() - told > 700) {
                            told = System.currentTimeMillis();
                            if (!progress.at(name, done, total)) throw new java.io.IOException("stopped");
                        }
                    }
                }
                v.clear();
                v.put(MediaStore.Downloads.IS_PENDING, 0);
                cr.update(item, v, null, null);
                toast(c, "Saved to Downloads: " + name);
            } finally {
                con.disconnect();
            }
        } catch (Exception e) {
            if (item != null) cr.delete(item, null, null);
            if (e instanceof java.io.IOException && !last) return false;
            toast(c, "Download failed: " + e.getMessage());
        }
        return true;
    }

    private static void toast(Context c, String msg) {
        new Handler(Looper.getMainLooper()).post(() -> Toast.makeText(c, msg, Toast.LENGTH_LONG).show());
    }
}
