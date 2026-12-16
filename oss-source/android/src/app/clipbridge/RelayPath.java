package app.clipbridge;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.*;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import javax.net.ssl.*;

/** The operator relay receives only login/routing metadata and end-to-end TLS records. */
final class RelayPath {
    static final int PORT=443, LINKED=1;
    private static final byte[] MAGIC="CBRELAY1".getBytes(StandardCharsets.US_ASCII);
    private static final Pattern DNS=Pattern.compile("(?=.{4,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?");
    final String host,room,client,pin,key;
    private final int tlsPort;

    private RelayPath(String host,String room,String client,String pin,String key,int tlsPort) {
        this.host=host;this.room=room;this.client=client;this.pin=pin;this.key=key;this.tlsPort=tlsPort;
    }
    static RelayPath parse(String text) {
        final URI u;
        try { u=new URI(text); } catch(URISyntaxException e) { throw new IllegalArgumentException(); }
        String host=u.getHost();
        if(!"clipbridge".equals(u.getScheme()) || host==null || u.getRawUserInfo()!=null || u.getRawFragment()!=null
            || !"/relay".equals(u.getRawPath()) || (u.getPort()!=-1 && u.getPort()!=PORT) || u.getRawQuery()==null)
            throw new IllegalArgumentException();
        host=host.toLowerCase(Locale.ROOT);
        String authority=u.getRawAuthority().toLowerCase(Locale.ROOT);
        if(!DNS.matcher(host).matches() || (!authority.equals(host) && !authority.equals(host+":443"))
            || host.endsWith(".localhost") || host.endsWith(".local") || host.endsWith(".internal"))
            throw new IllegalArgumentException();
        Map<String,String> fields=new HashMap<>();
        for(String f:u.getRawQuery().split("&",-1)) {
            int split=f.indexOf('=');
            if(split<1 || fields.put(f.substring(0,split),f.substring(split+1))!=null) throw new IllegalArgumentException();
        }
        String room=fields.get("room"),client=fields.get("client"),pin=fields.get("fp"),key=fields.get("key");
        if(fields.size()!=4 || room==null || !room.matches("[0-9a-f]{32}") ||
            pin==null || !pin.matches("[0-9a-f]{64}") || !token(client) || !token(key))
            throw new IllegalArgumentException();
        byte[] a=Base64.getUrlDecoder().decode(client), b=Base64.getUrlDecoder().decode(key);
        boolean reused=MessageDigest.isEqual(a,b);
        Arrays.fill(a,(byte)0);Arrays.fill(b,(byte)0);
        // Never give an operator the end-to-end secret as a relay credential.
        if(reused) throw new IllegalArgumentException();
        return new RelayPath(host,room,client,pin,key,PORT);
    }
    private static boolean token(String s) {
        if(s==null || !s.matches("[A-Za-z0-9_-]{43}")) return false;
        byte[] raw=Base64.getUrlDecoder().decode(s);
        try { return raw.length==32 && Base64.getUrlEncoder().withoutPadding().encodeToString(raw).equals(s); }
        finally { Arrays.fill(raw,(byte)0); }
    }
    String uri() { return "clipbridge://"+host+"/relay?room="+room+"&client="+client+"&fp="+pin+"&key="+key; }

    Socket bridge(int destination,Consumer<SSLSocket> opening) throws IOException {
        Socket tcp=new Socket();
        SSLSocket outer=null;
        boolean linked=false;
        try {
            tcp.connect(new InetSocketAddress(host,tlsPort),6000);
            tcp.setTcpNoDelay(true);tcp.setSoTimeout(9000);
            SSLSocketFactory system=(SSLSocketFactory)SSLSocketFactory.getDefault();
            outer=(SSLSocket)system.createSocket(tcp,host,tlsPort,true);
            if(opening!=null) opening.accept(outer);
            SSLParameters config=outer.getSSLParameters();
            config.setEndpointIdentificationAlgorithm("HTTPS");
            config.setServerNames(Collections.singletonList(new SNIHostName(host)));
            config.setProtocols(Wire.secureProtocols(outer));
            outer.setSSLParameters(config);
            outer.startHandshake(); // No routing credential before normal CA and hostname validation.
            InputStream in=outer.getInputStream();OutputStream out=outer.getOutputStream();
            byte[] login=login(destination);
            try { out.write(login);out.flush(); }
            finally { Arrays.fill(login,(byte)0); }
            if(in.read()!=LINKED) throw new IOException("Relay did not link");
            // Stream-only Socket: force layered JSSE/Conscrypt to use the OUTER
            // TLS streams rather than an underlying raw file descriptor.
            Socket nested=new TunnelSocket(outer,in,out);
            linked=true;return nested;
        } finally {
            if(!linked) try { if(outer!=null)outer.close();else tcp.close(); } catch(IOException ignored){}
        }
    }
    byte[] login(int destination) {
        if(destination!=Wire.PORT && destination!=Wire.AUDIO_PORT) throw new IllegalArgumentException();
        byte[] packet=new byte[58];
        System.arraycopy(MAGIC,0,packet,0,MAGIC.length);
        packet[8]=2;packet[9]=(byte)(destination==Wire.PORT?1:2);
        for(int i=0;i<16;i++) packet[10+i]=(byte)Integer.parseInt(room.substring(i*2,i*2+2),16);
        byte[] secret=Base64.getUrlDecoder().decode(client);
        try { System.arraycopy(secret,0,packet,26,secret.length); }
        finally { Arrays.fill(secret,(byte)0); }
        return packet;
    }

    private static final class TunnelSocket extends Socket {
        private final SSLSocket outer;
        private final InputStream in;
        private final OutputStream out;
        TunnelSocket(SSLSocket outer,InputStream in,OutputStream out) throws SocketException {
            super((SocketImpl)null); // Deliberately no raw socket descriptor.
            this.outer=outer;this.in=in;this.out=out;
        }
        @Override public InputStream getInputStream(){return in;}
        @Override public OutputStream getOutputStream(){return out;}
        @Override public boolean isConnected(){return outer.isConnected();}
        @Override public boolean isClosed(){return outer.isClosed();}
        @Override public boolean isBound(){return outer.isBound();}
        @Override public InetAddress getInetAddress(){return outer.getInetAddress();}
        @Override public InetAddress getLocalAddress(){return outer.getLocalAddress();}
        @Override public int getPort(){return outer.getPort();}
        @Override public int getLocalPort(){return outer.getLocalPort();}
        @Override public SocketAddress getRemoteSocketAddress(){return outer.getRemoteSocketAddress();}
        @Override public SocketAddress getLocalSocketAddress(){return outer.getLocalSocketAddress();}
        @Override public void setSoTimeout(int ms)throws SocketException{outer.setSoTimeout(ms);}
        @Override public int getSoTimeout()throws SocketException{return outer.getSoTimeout();}
        @Override public void setTcpNoDelay(boolean value)throws SocketException{outer.setTcpNoDelay(value);}
        @Override public boolean getTcpNoDelay()throws SocketException{return outer.getTcpNoDelay();}
        @Override public void close()throws IOException{outer.close();}
    }
}
