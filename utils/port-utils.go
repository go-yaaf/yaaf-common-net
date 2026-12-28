package utils

import (
	"sync"

	"github.com/go-yaaf/yaaf-common/entity"
)

type portDesc entity.Tuple[string, string]

var portUtilsOnce sync.Once
var portUtilsInst *PortUtilsStruct = nil

// PortUtilsStruct is a structure for port utilities that provides methods to get well-known port name and description
type PortUtilsStruct struct {
	portsMap map[int]portDesc
}

// PortUtils is a factory method that returns the singleton PortUtilsStruct instance.
func PortUtils() *PortUtilsStruct {
	portUtilsOnce.Do(func() {
		portUtilsInst = &PortUtilsStruct{portsMap: wellKnownPorts}
	})
	return portUtilsInst
}

// GetName returns the well-known port name, or an empty string if unknown.
func (t *PortUtilsStruct) GetName(port int) string {
	if desc, ok := t.portsMap[port]; ok {
		return desc.Key
	}
	return ""
}

// GetDescription returns the well-known port description, or an empty string if unknown.
func (t *PortUtilsStruct) GetDescription(port int) string {
	if desc, ok := t.portsMap[port]; ok {
		return desc.Value
	}
	return ""
}

var wellKnownPorts = map[int]portDesc{
	20:    {Key: "FTP", Value: "FTP Data Transfer"},                                 // TCP
	21:    {Key: "FTPC", Value: "FTP Control"},                                      // TCP
	22:    {Key: "SSH", Value: "Remote Shell Protocol"},                             // TCP/UDP
	23:    {Key: "TELNET", Value: "Telnet"},                                         // TCP
	24:    {Key: "LMTP", Value: "Local Mail Transfer Protocol"},                     // TCP
	25:    {Key: "SMTP", Value: "SMTP Email Routing"},                               // TCP
	37:    {Key: "TIME", Value: "Time Protocol"},                                    // TCP/UDP
	43:    {Key: "WHOIS", Value: "WHOIS Protocol"},                                  // TCP
	53:    {Key: "DNS", Value: "DNS Service"},                                       // TCP/UDP
	67:    {Key: "DHCP", Value: "DHCP Server"},                                      // UDP
	68:    {Key: "DHCP", Value: "DHCP Client"},                                      // UDP
	69:    {Key: "TFTP", Value: "Trivial File Transfer"},                            // UDP
	70:    {Key: "GOPHER", Value: "Gopher protocol"},                                // TCP
	79:    {Key: "FINGER", Value: "Finger protocol"},                                // TCP
	80:    {Key: "HTTP", Value: "HTTP Web Traffic"},                                 // TCP
	88:    {Key: "KERBEROS", Value: "Kerberos authentication"},                      // TCP/UDP
	95:    {Key: "SUPDUP", Value: "Terminal remote login"},                          // TCP
	101:   {Key: "NIC", Value: "NIC host name"},                                     // TCP
	102:   {Key: "TSAP", Value: "Service access point"},                             // TCP
	104:   {Key: "DICOM", Value: "Digital Imagine Communication"},                   // TCP/UDP
	107:   {Key: "RTELNET", Value: "Remote User Telnet service"},                    // TCP/UDP
	108:   {Key: "SNA", Value: "IBM SNA gateway"},                                   // TCP/UDP
	109:   {Key: "POP2", Value: "Post Office protocol V2"},                          // TCP
	110:   {Key: "POP3", Value: "Post Office protocol V3"},                          // TCP
	111:   {Key: "ONC RPC", Value: "Sun RPC"},                                       // TCP/UDP
	115:   {Key: "SFTP", Value: "Simple File Transfer Protocol"},                    // TCP
	119:   {Key: "NNTP", Value: "NNTP Usenet"},                                      // TCP
	123:   {Key: "NTP", Value: "NTP Time Synchronization"},                          // UDP
	135:   {Key: "DCE/RPC", Value: "Microsoft RPC"},                                 // TCP/UDP
	137:   {Key: "NetBIOS", Value: "NetBIOS Name Service"},                          // UDP
	138:   {Key: "NetBIOS", Value: "NetBIOS Datagram Service"},                      // UDP
	139:   {Key: "NetBIOS", Value: "NetBIOS Session Service"},                       // TCP
	143:   {Key: "IMAP", Value: "IMAP Email Retrieval"},                             // TCP
	161:   {Key: "SNMP", Value: "Simple Network Management Protocol"},               // UDP
	162:   {Key: "SNMP Trap", Value: "Simple Network Management Protocol"},          // UDP
	179:   {Key: "BGP", Value: "BGP Routing Protocol"},                              // TCP
	389:   {Key: "LDAP", Value: "LDAP Directory Services"},                          // TCP/UDP
	443:   {Key: "HTTPS", Value: "HTTPS Secure Web Traffic"},                        // TCP
	445:   {Key: "SMB", Value: "Microsoft SMB File Sharing"},                        // TCP
	465:   {Key: "SMTP TLS", Value: "SMTP Submission over TLS"},                     // TCP
	500:   {Key: "ISAKMP", Value: "ISAKMP / IKE VPN Key Exchange"},                  // UDP
	514:   {Key: "SYSLOG", Value: "Syslog"},                                         // UDP
	520:   {Key: "RIP", Value: "RIP Routing Protocol"},                              // UDP
	587:   {Key: "SMTP Submission", Value: "SMTP Submission"},                       // TCP
	601:   {Key: "RSYSLOG", Value: "Reliable Syslog Service"},                       // TCP
	631:   {Key: "IPP", Value: "Internet Printing Protocol"},                        // TCP
	636:   {Key: "LDAPS", Value: "Secure LDAP"},                                     // TCP
	684:   {Key: "CORBA", Value: "CORBA IIOP SSL"},                                  // TCP/UDP
	802:   {Key: "MODBUS", Value: "MODBUS TCP Security"},                            // TCP/UDP
	829:   {Key: "CMP", Value: "Certificate Management Protocol"},                   // TCP
	853:   {Key: "DNSSEC", Value: "DNS over TLS"},                                   // TCP/UDP
	873:   {Key: "RSYNC", Value: "file synchronization protocol"},                   // TCP
	989:   {Key: "FTPS", Value: "FTP data over TLS/SSL"},                            // TCP/UDP
	990:   {Key: "FTPS", Value: "FTP control over TLS/SSL"},                         // TCP/UDP
	991:   {Key: "NAS", Value: "Netnews Administration System"},                     // TCP/UDP
	992:   {Key: "TELNETS", Value: "Telnet over TLS/SSL"},                           // TCP/UDP
	993:   {Key: "IMAPS", Value: "IMAP over TLS/SSL"},                               // TCP/UDP
	995:   {Key: "POP3S", Value: "POP3 over TLS/SSL"},                               // TCP/UDP
	1194:  {Key: "OpenVPN", Value: "Open VPN"},                                      // TCP/UDP
	1293:  {Key: "IPSEC", Value: "Internet Protocol Security"},                      // TCP/UDP
	1433:  {Key: "MSSQL", Value: "Microsoft SQL Server"},                            // TCP/UDP
	1434:  {Key: "MSSQLMon", Value: "Microsoft SQL Monitor"},                        // TCP/UDP
	1512:  {Key: "WINS", Value: "Microsoft Windows Internet Name Service"},          // TCP/UDP
	1521:  {Key: "ORACLEDB", Value: "Oracle Database Listener"},                     // TCP
	1527:  {Key: "SQL*Net", Value: "Oracle Net Services"},                           // TCP/UDP
	1589:  {Key: "VQP", Value: "Cisco VLAN Query protocol"},                         // TCP/UDP
	1701:  {Key: "L2F", Value: "Layer 2 Forwarding protocol"},                       // TCP/UDP
	1723:  {Key: "PPTP", Value: "PTP Tunneling"},                                    // TCP
	1812:  {Key: "RADIUS Auth", Value: "RADIUS Authentication"},                     // UDP
	1813:  {Key: "RADIUS Acc", Value: "RADIUS Accounting"},                          // UDP
	1883:  {Key: "MQTT", Value: "MQ Telemetry Transport"},                           // TCP/UDP
	1891:  {Key: "MSMQ", Value: "Microsoft Message Queue"},                          // TCP/UDP
	1900:  {Key: "SSDP", Value: "SSDP UPnP Discovery"},                              // UDP
	1998:  {Key: "XOT", Value: "Cisco X.25 over TCP"},                               // TCP/UDP
	2000:  {Key: "SCCP", Value: "Cisco Skinny Client Control Protocol "},            // TCP/UDP
	2049:  {Key: "NFS", Value: "Network File System"},                               // TCP/UDP
	2083:  {Key: "RADSEC", Value: "Secure RADIUS Service"},                          // TCP/UDP
	2181:  {Key: "ZooKeeper", Value: "Apache ZooKeeper"},                            // TCP
	2375:  {Key: "DOCKER", Value: "Docker Remote API (Unsecured)"},                  // TCP
	2376:  {Key: "DOCKERS", Value: "Docker Remote API (TLS)"},                       // TCP
	2761:  {Key: "ISCL", Value: "DICOM over Integrated Secure Communication Layer"}, // TCP/UDP
	2762:  {Key: "DICOMTLS", Value: "DICOM over TLS"},                               // TCP/UDP
	2775:  {Key: "SMPP", Value: "Short Message P2P"},                                // TCP/UDP
	3268:  {Key: "GCLDAP", Value: "Global Catalog LDAP"},                            // TCP
	3306:  {Key: "MySQL", Value: "MySQL Database"},                                  // TCP
	3389:  {Key: "RDP", Value: "Microsoft Remote Desktop"},                          // TCP
	3478:  {Key: "STUN", Value: "STUN / TURN (WebRTC)"},                             // UDP
	3868:  {Key: "DIAMETER", Value: "Diameter base protocol"},                       // TCP
	4195:  {Key: "AWS", Value: "AWS protocol for cloud remoting"},                   // TCP/UDP
	4460:  {Key: "NTS", Value: "Network Time Security Key Establishment"},           // TCP
	4486:  {Key: "ICMS", Value: "Integrated Client Message Service"},                // TCP/UDP
	4500:  {Key: "IPSec NAT-T", Value: "IPSec NAT-Traversal"},                       // UDP
	5000:  {Key: "UPnP", Value: "UPnP / Flask / Docker"},                            // TCP
	5004:  {Key: "RTP", Value: "Real-time Transport media data"},                    // TCP/UDP
	5005:  {Key: "RTCP", Value: "Real-time Transport media control"},                // TCP/UDP
	5060:  {Key: "SIP", Value: "SIP VoIP Signaling"},                                // TCP/UDP
	5269:  {Key: "XMPP", Value: "Extensible Messaging and Presence Protocol"},       // TCP
	5280:  {Key: "XMPP", Value: "Extensible Messaging and Presence Protocol"},       // TCP
	5281:  {Key: "XMPP", Value: "Extensible Messaging and Presence Protocol"},       // TCP
	5298:  {Key: "XMPP", Value: "Extensible Messaging and Presence Protocol"},       // TCP/UDP
	5349:  {Key: "STUN", Value: "STUN/TURN over TLS"},                               // TCP/UDP
	5353:  {Key: "mDNS", Value: "Multicast DNS / Bonjour"},                          // UDP
	5402:  {Key: "MFTP", Value: "Multicast File Transfer Protocol"},                 // TCP/UDP
	5432:  {Key: "PGSQL", Value: "PostgreSQL Database"},                             // TCP
	5670:  {Key: "FILEMQ", Value: "ZeroMQ File Message Queuing"},                    // TCP
	5671:  {Key: "AMQPS", Value: "AMQP over TLS"},                                   // TCP
	5672:  {Key: "AMQP", Value: "RabbitMQ / AMQP"},                                  // TCP
	5900:  {Key: "VNC", Value: "VNC Remote Desktop"},                                // TCP/UDP
	6343:  {Key: "SFLOW", Value: "sFlow traffic monitoring"},                        // UDP
	6379:  {Key: "REDIS", Value: "Redis Database"},                                  // TCP
	6443:  {Key: "Kubernetes", Value: "Kubernetes API Server"},                      // TCP
	6514:  {Key: "SYSLOG-TLS", Value: "Syslog over TLS"},                            // TCP/UDP
	6622:  {Key: "MFTP", Value: "Multicast File Transfer Protocol"},                 // TCP/UDP
	6653:  {Key: "OpenFlow", Value: "OpenFlow"},                                     // TCP
	6697:  {Key: "IRC-SSL", Value: "IRC over SSL"},                                  // TCP
	6881:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6882:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6883:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6884:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6885:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6886:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6887:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6888:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6889:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	6890:  {Key: "BitTorrent", Value: "BitTorrent"},                                 // TCP/UDP
	7400:  {Key: "RTPS", Value: "RTPS DDS Discovery"},                               // TCP/UDP
	7401:  {Key: "RTPS", Value: "RTPS DDS User Traffic"},                            // TCP/UDP
	7402:  {Key: "RTPS", Value: "RTPS DDS Meta Traffic"},                            // TCP/UDP
	8008:  {Key: "HTTP", Value: "HTTP Alternative port"},                            // TCP
	8080:  {Key: "HTTP", Value: "HTTP Alternative port"},                            // TCP
	8443:  {Key: "HTTPS", Value: "HTTPS Alternative port"},                          // TCP
	8883:  {Key: "SMQTT", Value: "MQTT over TLS"},                                   // TCP/UDP
	8888:  {Key: "WebRTC", Value: "WebRTC"},                                         // TCP
	8889:  {Key: "WebRTC", Value: "WebRTC"},                                         // TCP
	9092:  {Key: "KAFKA", Value: "Apache Kafka"},                                    // TCP
	9150:  {Key: "TOR", Value: "Tor Browser"},                                       // TCP
	9200:  {Key: "Elasticsearch", Value: "Elasticsearch REST API"},                  // TCP
	9899:  {Key: "SCTP", Value: "SCTP tunneling"},                                   // UDP
	10443: {Key: "SSLVPN", Value: "Secured VPN access over SSL"},                    // TCP
	11211: {Key: "Memcached", Value: "Memcached"},                                   // TCP
	11214: {Key: "Memcached", Value: "Memcached Incoming SSL proxy"},                // TCP
	11215: {Key: "Memcached", Value: "Memcached Outgoing SSL proxy"},                // TCP
}
