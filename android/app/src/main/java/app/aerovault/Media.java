package app.aerovault;

import android.content.ContentUris;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.provider.MediaStore;

import java.util.ArrayList;
import java.util.List;

/** Photos and videos on the phone, from Android's media library. */
final class Media {
    private Media() {}

    static final class Item {
        String key, name, mime, relPath;
        Uri uri;
        long size, taken; // taken: ms
        boolean video;
    }

    static List<Item> list(Context c) {
        List<Item> out = new ArrayList<>();
        query(c, MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL), false, out);
        if (Prefs.videos(c)) query(c, MediaStore.Video.Media.getContentUri(MediaStore.VOLUME_EXTERNAL), true, out);
        out.sort((a, b) -> Long.compare(a.taken, b.taken)); // oldest first: the timeline fills in order
        return out;
    }

    /** A folder of photos on the phone, as Android's media library knows it. */
    static final class Album {
        String relPath, name;
        int count;
    }

    /** The phone's photo and video folders, the biggest first. */
    static List<Album> albums(Context c) {
        java.util.Map<String, Album> m = new java.util.HashMap<>();
        Uri[] tables = {MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL), MediaStore.Video.Media.getContentUri(MediaStore.VOLUME_EXTERNAL)};
        for (Uri t : tables) {
            try (Cursor cur = c.getContentResolver().query(t, new String[]{MediaStore.MediaColumns.RELATIVE_PATH}, null, null, null)) {
                if (cur == null) continue;
                while (cur.moveToNext()) {
                    String p = cur.getString(0);
                    if (p == null || p.isEmpty()) continue;
                    Album a = m.get(p);
                    if (a == null) {
                        a = new Album();
                        a.relPath = p;
                        a.name = label(p);
                        m.put(p, a);
                    }
                    a.count++;
                }
            }
        }
        List<Album> out = new ArrayList<>(m.values());
        out.sort((a, b) -> b.count != a.count ? Integer.compare(b.count, a.count) : a.name.compareToIgnoreCase(b.name));
        return out;
    }

    /** "DCIM/Camera/" → "Camera"; WhatsApp's long path → "WhatsApp Images". */
    static String label(String relPath) {
        String p = relPath.replaceAll("/+$", "");
        int i = p.lastIndexOf('/');
        return i >= 0 ? p.substring(i + 1) : p;
    }

    /** Whether the folder is the camera's: those keep going straight into the backup folder. */
    static boolean camera(String relPath) {
        return relPath == null || relPath.startsWith("DCIM/");
    }

    private static void query(Context c, Uri table, boolean video, List<Item> out) {
        String[] cols = {
                MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DISPLAY_NAME, MediaStore.MediaColumns.SIZE,
                MediaStore.MediaColumns.DATE_TAKEN, MediaStore.MediaColumns.DATE_ADDED, MediaStore.MediaColumns.DATE_MODIFIED,
                MediaStore.MediaColumns.MIME_TYPE, MediaStore.MediaColumns.RELATIVE_PATH,
        };
        StringBuilder where = new StringBuilder(MediaStore.MediaColumns.DATE_ADDED + ">=?");
        List<String> args = new ArrayList<>();
        args.add(String.valueOf(Prefs.since(c)));
        java.util.Set<String> albums = Prefs.albums(c);
        if (albums != null) {
            if (albums.isEmpty()) return;
            where.append(" AND ").append(MediaStore.MediaColumns.RELATIVE_PATH).append(" IN (");
            int i = 0;
            for (String a : albums) {
                where.append(i++ == 0 ? "?" : ",?");
                args.add(a);
            }
            where.append(")");
        } else if (Prefs.cameraOnly(c)) {
            where.append(" AND ").append(MediaStore.MediaColumns.RELATIVE_PATH).append(" LIKE ?");
            args.add("DCIM/%");
        }
        try (Cursor cur = c.getContentResolver().query(table, cols, where.toString(), args.toArray(new String[0]), null)) {
            if (cur == null) return;
            while (cur.moveToNext()) {
                Item it = new Item();
                long id = cur.getLong(0);
                it.name = cur.getString(1);
                it.size = cur.getLong(2);
                long taken = cur.isNull(3) ? 0 : cur.getLong(3);
                if (taken <= 0) taken = cur.getLong(5) * 1000;
                if (taken <= 0) taken = cur.getLong(4) * 1000;
                it.taken = taken;
                it.mime = cur.getString(6);
                it.relPath = cur.getString(7);
                it.video = video;
                it.uri = ContentUris.withAppendedId(table, id);
                it.key = (video ? "v" : "i") + id;
                if (it.name != null && it.size > 0) out.add(it);
            }
        }
    }
}
