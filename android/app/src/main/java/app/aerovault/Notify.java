package app.aerovault;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;

final class Notify {
    private Notify() {}

    static final String BACKUP = "backup";
    static final String ALERTS = "alerts";
    static final int PROGRESS_ID = 1;
    static final int ALERT_ID = 2;
    static final int DOWNLOAD_ID = 3;

    static void channels(Context c) {
        NotificationManager nm = c.getSystemService(NotificationManager.class);
        NotificationChannel p = new NotificationChannel(BACKUP, "Photo backup progress", NotificationManager.IMPORTANCE_LOW);
        p.setShowBadge(false);
        nm.createNotificationChannel(p);
        nm.createNotificationChannel(new NotificationChannel(ALERTS, "Backup needs you", NotificationManager.IMPORTANCE_DEFAULT));
    }

    private static PendingIntent open(Context c, Class<?> cls) {
        Intent i = new Intent(c, cls).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        return PendingIntent.getActivity(c, 0, i, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }

    static Notification progress(Context c, String text, int done, int total) {
        channels(c);
        Notification.Builder b = new Notification.Builder(c, BACKUP)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle("Backing up to AeroVault")
                .setContentText(text)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setContentIntent(open(c, BackupActivity.class));
        if (total > 0) b.setProgress(total, done, false);
        return b.build();
    }

    /** Something the user has to do (sign in again, storage full). */
    static void alert(Context c, String title, String text) {
        channels(c);
        Notification n = new Notification.Builder(c, ALERTS)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle(title)
                .setContentText(text)
                .setStyle(new Notification.BigTextStyle().bigText(text))
                .setAutoCancel(true)
                .setContentIntent(open(c, MainActivity.class))
                .build();
        try {
            c.getSystemService(NotificationManager.class).notify(ALERT_ID, n);
        } catch (SecurityException ignored) { // notifications not allowed
        }
    }

    static void clearAlert(Context c) {
        c.getSystemService(NotificationManager.class).cancel(ALERT_ID);
    }
}
