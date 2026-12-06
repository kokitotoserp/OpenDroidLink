package org.opendroidlink.app;
import android.app.*;
import android.content.*;
import android.graphics.*;
import android.hardware.display.*;
import android.media.*;
import android.media.projection.*;
import android.net.*;
import android.os.*;
import android.util.DisplayMetrics;
import android.view.WindowManager;
import java.io.*;
import java.net.*;
import java.nio.*;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.*;
import java.util.concurrent.*;

public class CaptureService extends Service {
    public static volatile String status="Not sharing. Connect to trusted Wi-Fi and press Start.";
    public static volatile boolean running=false;
    private volatile byte[] frame;
    private volatile ServerSocket server;
    private final Set<Socket> clients=Collections.newSetFromMap(new ConcurrentHashMap<Socket,Boolean>());
    private final ExecutorService workers=Executors.newFixedThreadPool(2);
    private HandlerThread captureThread;
    private Handler handler;
    private MediaProjection projection;
    private VirtualDisplay display;
    private ImageReader reader;
    private Bitmap bitmap;
    private long lastFrame;
    private int width,height,density;
    private String token;
    private InetAddress ip;
    private boolean closing;
    @Override public IBinder onBind(Intent i){return null;}
    @Override public int onStartCommand(Intent i,int flags,int id){
        if(i!=null&&"stop".equals(i.getAction())){stopSelf();return START_NOT_STICKY;}
        if(running)return START_NOT_STICKY;
        if(i==null){stopSelf();return START_NOT_STICKY;}
        if("stop".equals(i.getAction())){stopSelf();return START_NOT_STICKY;}
        NotificationManager nm=getSystemService(NotificationManager.class);
        if(Build.VERSION.SDK_INT>=26)nm.createNotificationChannel(new NotificationChannel("screen","Screen sharing",NotificationManager.IMPORTANCE_LOW));
        Intent st=new Intent(this,CaptureService.class).setAction("stop");
        PendingIntent pi=PendingIntent.getService(this,0,st,PendingIntent.FLAG_UPDATE_CURRENT|PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder nb=Build.VERSION.SDK_INT>=26?new Notification.Builder(this,"screen"):new Notification.Builder(this);
        nb.setContentTitle("OpenDroidLink is sharing your screen").setContentText("Tap Stop to end sharing").setSmallIcon(android.R.drawable.ic_menu_camera).setOngoing(true).addAction(android.R.drawable.ic_menu_close_clear_cancel,"Stop",pi);
        startForeground(1,nb.build());
        try {
            ip=wifiAddress();if(ip==null)throw new IOException("Connect to Wi-Fi first");
            byte[] random=new byte[24];new SecureRandom().nextBytes(random);token=android.util.Base64.encodeToString(random,android.util.Base64.URL_SAFE|android.util.Base64.NO_WRAP|android.util.Base64.NO_PADDING);
            server=new ServerSocket();server.setReuseAddress(true);server.bind(new InetSocketAddress(ip,8080));
            Intent data=i.getParcelableExtra("data");
            projection=getSystemService(MediaProjectionManager.class).getMediaProjection(i.getIntExtra("result",Activity.RESULT_CANCELED),data);
            if(projection==null)throw new IOException("Screen sharing permission denied");
            captureThread=new HandlerThread("ScreenCapture");captureThread.start();handler=new Handler(captureThread.getLooper());
            DisplayMetrics m=new DisplayMetrics();getSystemService(WindowManager.class).getDefaultDisplay().getRealMetrics(m);density=m.densityDpi;
            float scale=Math.min(1f,1000f/Math.max(m.widthPixels,m.heightPixels));width=Math.max(1,Math.round(m.widthPixels*scale));height=Math.max(1,Math.round(m.heightPixels*scale));
            projection.registerCallback(new MediaProjection.Callback(){@Override public void onStop(){stopSelf();}@Override public void onCapturedContentResize(int w,int h){if(!running||w<1||h<1)return;float s=Math.min(1f,1000f/Math.max(w,h));int nw=Math.max(1,Math.round(w*s)),nh=Math.max(1,Math.round(h*s));if(nw==width&&nh==height)return;try{replaceReader(nw,nh);}catch(Exception e){stopSelf();}}},handler);
            reader=createReader(width,height);display=projection.createVirtualDisplay("OpenDroidLink",width,height,density,DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,reader.getSurface(),null,handler);
            running=true;status="Sharing on trusted Wi-Fi. Enter this URL in Windows:\nhttp://"+ip.getHostAddress()+":8080/stream.mjpeg?token="+token+"\n\nStop sharing to revoke this session.";
            new Thread(this::accept,"ScreenServer").start();
        } catch(Exception e){status="Could not start: "+e.getMessage();stopSelf();}
        return START_NOT_STICKY;
    }
    private InetAddress wifiAddress(){ConnectivityManager cm=getSystemService(ConnectivityManager.class);for(Network n:cm.getAllNetworks()){NetworkCapabilities c=cm.getNetworkCapabilities(n);if(c==null||!c.hasTransport(NetworkCapabilities.TRANSPORT_WIFI))continue;LinkProperties p=cm.getLinkProperties(n);if(p==null)continue;for(LinkAddress a:p.getLinkAddresses())if(a.getAddress() instanceof Inet4Address&&!a.getAddress().isLoopbackAddress())return a.getAddress();}return null;}
    private ImageReader createReader(int w,int h){ImageReader r=ImageReader.newInstance(w,h,PixelFormat.RGBA_8888,2);r.setOnImageAvailableListener(this::onImage,handler);return r;}
    private void replaceReader(int w,int h){ImageReader old=reader;reader=createReader(w,h);display.resize(w,h,density);display.setSurface(reader.getSurface());width=w;height=h;if(old!=null)old.close();}
    private void onImage(ImageReader r){try(Image img=r.acquireLatestImage()){if(img==null)return;long now=SystemClock.elapsedRealtime();if(now-lastFrame<80)return;lastFrame=now;Image.Plane plane=img.getPlanes()[0];int stride=plane.getRowStride()/plane.getPixelStride();int w=img.getWidth(),h=img.getHeight();if(bitmap==null||bitmap.getWidth()!=stride||bitmap.getHeight()!=h){if(bitmap!=null)bitmap.recycle();bitmap=Bitmap.createBitmap(stride,h,Bitmap.Config.ARGB_8888);}ByteBuffer b=plane.getBuffer();b.rewind();int need=stride*h*4;if(b.remaining()<need){ByteBuffer padded=ByteBuffer.allocate(need);padded.put(b);padded.rewind();b=padded;}bitmap.copyPixelsFromBuffer(b);Bitmap cropped=Bitmap.createBitmap(bitmap,0,0,w,h);ByteArrayOutputStream out=new ByteArrayOutputStream();cropped.compress(Bitmap.CompressFormat.JPEG,75,out);frame=out.toByteArray();if(cropped!=bitmap)cropped.recycle();}catch(RuntimeException ignored){}}
    private void accept(){while(running){try{Socket s=server.accept();if(clients.size()>=2){s.close();continue;}clients.add(s);workers.execute(()->serve(s));}catch(Exception e){if(running)stopSelf();break;}}}
    private String line(InputStream in)throws IOException{ByteArrayOutputStream b=new ByteArrayOutputStream();for(int i=0;i<8192;i++){int c=in.read();if(c<0)throw new EOFException();if(c=='\n')return b.toString("US-ASCII").trim();b.write(c);}throw new IOException("Header too long");}
    private void serve(Socket s){try(Socket socket=s){socket.setSoTimeout(5000);InputStream in=socket.getInputStream();OutputStream out=socket.getOutputStream();String req=line(in);boolean end=false;for(int i=0;i<40;i++){if(line(in).isEmpty()){end=true;break;}}if(!end)return;String expected="GET /stream.mjpeg?token="+token+" HTTP/";if(!req.startsWith(expected)){out.write("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".getBytes(StandardCharsets.US_ASCII));return;}out.write("HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n".getBytes(StandardCharsets.US_ASCII));byte[] last=null;while(running&&!socket.isClosed()){byte[] f=frame;if(f!=null&&f!=last){out.write(("--frame\r\nContent-Type: image/jpeg\r\nContent-Length: "+f.length+"\r\n\r\n").getBytes(StandardCharsets.US_ASCII));out.write(f);out.write(new byte[]{13,10});out.flush();last=f;}Thread.sleep(65);}}catch(Exception ignored){}finally{clients.remove(s);}}
    @Override public void onDestroy(){closing=true;running=false;frame=null;try{if(server!=null)server.close();}catch(Exception ignored){}for(Socket s:clients)try{s.close();}catch(Exception ignored){}workers.shutdownNow();if(display!=null)display.release();if(reader!=null)reader.close();if(projection!=null)projection.stop();if(captureThread!=null)captureThread.quitSafely();if(!status.startsWith("Could not start"))status="Not sharing. Previous link is revoked.";stopForeground(true);super.onDestroy();}
}
