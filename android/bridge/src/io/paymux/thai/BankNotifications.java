package io.paymux.thai;

import android.app.Notification;
import android.os.Bundle;
import android.service.notification.NotificationListenerService;
import android.service.notification.StatusBarNotification;

public final class BankNotifications extends NotificationListenerService {
    @Override public void onNotificationPosted(StatusBarNotification status) {
        Bundle extras = status.getNotification().extras;
        if (extras == null) return;
        CharSequence body = extras.getCharSequence(Notification.EXTRA_BIG_TEXT);
        if (body == null) body = extras.getCharSequence(Notification.EXTRA_TEXT);
        if (body == null) return;
        CharSequence title = extras.getCharSequence(Notification.EXTRA_TITLE);
        Delivery.enqueue(this, "notification", status.getPackageName(),
                title == null ? body.toString() : title + "\n" + body, status.getPostTime());
    }
}
