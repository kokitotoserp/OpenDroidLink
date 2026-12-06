package org.opendroidlink.app;
import android.app.Activity;
import android.content.Intent;
import android.media.projection.MediaProjectionManager;
import android.os.Bundle;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.widget.*;
import android.graphics.Typeface;

public class MainActivity extends Activity {
    private TextView info;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Runnable refresh = new Runnable() { public void run() { if(info!=null) info.setText(CaptureService.status); handler.postDelayed(this,800); }};
    @Override public void onCreate(Bundle b) {
        super.onCreate(b);
        LinearLayout l=new LinearLayout(this); l.setOrientation(LinearLayout.VERTICAL); l.setPadding(32,40,32,24);
        TextView title=new TextView(this);title.setText("OpenDroidLink");title.setTextSize(28);title.setTypeface(null,Typeface.BOLD);l.addView(title);
        TextView intro=new TextView(this);intro.setText("Screen sharing for your PC. Use a trusted local Wi-Fi only. Video is not encrypted. No accessibility or developer mode required. Stop sharing before opening private information.");intro.setTextSize(16);l.addView(intro);
        Button start=new Button(this);start.setText("Start screen sharing");l.addView(start);
        start.setOnClickListener(v->{ if(CaptureService.running){Toast.makeText(this,"Stop the current session first",Toast.LENGTH_SHORT).show();return;} MediaProjectionManager m=getSystemService(MediaProjectionManager.class);startActivityForResult(m.createScreenCaptureIntent(),100); });
        Button stop=new Button(this);stop.setText("Stop sharing");l.addView(stop);stop.setOnClickListener(v->stopService(new Intent(this,CaptureService.class)));
        info=new TextView(this);info.setTextIsSelectable(true);info.setTextSize(16);l.addView(info);setContentView(l);
        if(Build.VERSION.SDK_INT>=33 && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)!=android.content.pm.PackageManager.PERMISSION_GRANTED)requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS},101);
    }
    @Override protected void onResume(){super.onResume();handler.removeCallbacks(refresh);handler.post(refresh);}
    @Override protected void onPause(){handler.removeCallbacks(refresh);super.onPause();}
    @Override protected void onActivityResult(int request,int result,Intent data){super.onActivityResult(request,result,data);if(request==100&&result==RESULT_OK&&data!=null){Intent s=new Intent(this,CaptureService.class).putExtra("result",result).putExtra("data",data);if(Build.VERSION.SDK_INT>=26)startForegroundService(s);else startService(s);}}
}
