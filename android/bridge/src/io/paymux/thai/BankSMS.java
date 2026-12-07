package io.paymux.thai;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.provider.Telephony;
import android.telephony.SmsMessage;

public final class BankSMS extends BroadcastReceiver {
    @Override public void onReceive(Context context, Intent intent) {
        if (!Telephony.Sms.Intents.SMS_RECEIVED_ACTION.equals(intent.getAction())) return;
        SmsMessage[] parts = Telephony.Sms.Intents.getMessagesFromIntent(intent);
        if (parts == null || parts.length == 0 || parts[0] == null) return;
        String sender = parts[0].getDisplayOriginatingAddress();
        if (sender == null) return;
        StringBuilder body = new StringBuilder();
        for (SmsMessage part : parts) {
            if (part == null || !sender.equals(part.getDisplayOriginatingAddress())) return;
            body.append(part.getDisplayMessageBody());
        }
        Delivery.enqueue(context, "sms", sender, body.toString(), parts[0].getTimestampMillis());
    }
}
