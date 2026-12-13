package app.aerovault;

import android.app.PendingIntent;
import android.appwidget.AppWidgetManager;
import android.appwidget.AppWidgetProvider;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.view.View;
import android.widget.RemoteViews;

/** Home-screen widget: how the photo backup is doing, and "Back up now". */
public class Widget extends AppWidgetProvider {
    static final String NOW = "app.aerovault.BACKUP_NOW";

    @Override
    public void onUpdate(Context c, AppWidgetManager m, int[] ids) {
        m.updateAppWidget(ids, views(c));
    }

    @Override
    public void onReceive(Context c, Intent i) {
        if (NOW.equals(i.getAction())) {
            if (!Prefs.backupOn(c) || Prefs.server(c).isEmpty()) {
                c.startActivity(new Intent(c, BackupActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
                return;
            }
            Prefs.status(c, "Starting…");
            BackupScheduler.now(c);
            return;
        }
        super.onReceive(c, i);
    }

    /** Redraws the widgets on the home screen (after the status changed). */
    static void refresh(Context c) {
        try {
            AppWidgetManager m = AppWidgetManager.getInstance(c);
            int[] ids = m.getAppWidgetIds(new ComponentName(c, Widget.class));
            if (ids.length > 0) m.updateAppWidget(ids, views(c));
        } catch (RuntimeException ignored) { // no widgets on this device
        }
    }

    private static RemoteViews views(Context c) {
        RemoteViews v = new RemoteViews(c.getPackageName(), R.layout.widget);
        String s = Prefs.status(c);
        if (Prefs.server(c).isEmpty()) s = "Not connected. Tap to set up.";
        else if (!Prefs.backupOn(c)) s = "Photo backup is off. Tap to turn it on.";
        else if (s.isEmpty()) s = "Waiting for the first run…";
        v.setTextViewText(R.id.w_status, s);
        try (DoneDb db = new DoneDb(c)) {
            v.setTextViewText(R.id.w_count, db.count() + " backed up");
        }
        v.setViewVisibility(R.id.w_now, Prefs.backupOn(c) ? View.VISIBLE : View.GONE);

        int flags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        Intent open = new Intent(c, Prefs.server(c).isEmpty() ? MainActivity.class : BackupActivity.class)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        v.setOnClickPendingIntent(R.id.w_root, PendingIntent.getActivity(c, 1, open, flags));
        Intent now = new Intent(c, Widget.class).setAction(NOW);
        v.setOnClickPendingIntent(R.id.w_now, PendingIntent.getBroadcast(c, 2, now, flags));
        return v;
    }
}
