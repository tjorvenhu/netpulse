/**
 * The page the User-Agent of the agent links to (/about/measurements), and the form for opt-out
 * and abuse reports. Facts from docs/security/abuse-and-opt-out.md and protocol/params.go.
 */
export const about = {
  title: 'About the measurements',
  description: 'What the nodes of {brand} send to the Internet, how often, and how to stop it.',
  whatTitle: 'What is measured and why',
  what1:
    'Nodes run by volunteers and by the platform send small measurements to public Internet infrastructure: name servers, websites, cloud regions, exchange points and time servers.',
  what2:
    'The results show where the Internet works and where it does not. This site publishes them as aggregates by country, network and service.',
  what3:
    'The nodes run fixed measurement modules. They cannot run commands or other code sent to them.',
  typesTitle: 'Measurement types',
  typesText:
    'The agent can run these measurements and the throughput test described below. It has no other modules.',
  typeColumn: 'Type',
  sentColumn: 'What is sent',
  types: {
    ping: 'ICMP echo requests. At most 20 packets of at most 1400 bytes, at least 100 ms apart.',
    dns: 'One DNS query to a name server.',
    http: 'One GET or HEAD request. At most 1 MiB of the response is read, then discarded. No cookies, no credentials, no request body.',
    tcp: 'A TCP connection is opened and closed again.',
    tls: 'A TLS handshake. No application data is sent.',
    ntp: 'A time query to an NTP server, at most 4 samples.',
    quic: 'A QUIC handshake.',
    traceroute: 'Packets with a rising TTL toward the target, at most 3 per hop.',
  },
  throughput: 'Throughput tests measure how fast a connection downloads and uploads. They have their own rules:',
  throughputRules: {
    targets:
      'They run only against servers the platform operates itself. The node accepts no other address for this test.',
    consent:
      'They are off by default. The operator of a node turns them on and sets a daily budget, 100 MiB unless changed.',
    mobile: 'They never run over mobile or metered connections.',
    size: 'One test lasts at most 15 seconds and moves at most 25 MiB. The operator can raise the amount to 200 MiB. The platform plans at most one test every 6 hours per node.',
    published:
      'This site publishes the median of many nodes in several networks, never the speed of a single node.',
  },
  limitsTitle: 'Limits',
  limits: {
    approved:
      'Only approved targets. A person reviewed every target and recorded why it may be measured: a public service, documented by its operator, or with permission.',
    noScan:
      'No scanning. No address ranges and no port ranges. Ports come from a fixed list per measurement type.',
    private:
      'Private networks are never measured. Loopback, private, link-local, carrier NAT and multicast addresses are refused, also after DNS resolution and redirects.',
    rate: 'One task runs at most every 30 seconds per node. A traceroute runs at most every 5 minutes per node.',
    target:
      'By default a target receives at most 60 requests per minute from the whole network, from at most 50 nodes. A reviewer can set other limits for a single target.',
    jitter:
      'Tasks start at random offsets, so that nodes do not reach a target in the same second.',
  },
  recognizeTitle: 'How to recognize the traffic',
  recognize1:
    'HTTP requests carry this User-Agent. The installation sets the link, so it differs between installations.',
  recognize2:
    'The requests come from many networks, because nodes run on the machines of contributors. The platform publishes no list of node addresses.',
  recognize3:
    'Other protocols carry no identification. Traffic that does not match the list of measurement types is not from these nodes.',
  optOutTitle: 'Stop measurements against your systems',
  optOut1: 'Send a request with the form. You do not need to give a reason. Name one of these:',
  optOutScope: {
    prefix: 'an address or prefix, such as 192.0.2.0/24',
    host: 'a hostname, such as ns1.example.org',
    domain: 'a domain with all names below it',
    asn: 'an autonomous system, such as AS64500',
  },
  optOut2:
    'Give a contact address. The operators use it to confirm the scope and to tell you when the block is active.',
  optOut3:
    'Nodes in contact with the controller stop within about two minutes after an operator saved the block. Nodes that lost contact stop when their plan expires, at most 6 hours later.',
  optOut4:
    'A block stops measurements to your systems. Traceroutes to other targets can still pass through your routers.',
  optOutAction: 'Request an opt-out',
  abuseAction: 'Report abuse',
  abuseText: 'If the traffic caused harm or broke one of the limits above, report it as abuse.',
};

export const report = {
  title: 'Opt-out and abuse report',
  description:
    'Ask to stop measurements against your systems, report abuse, or ask to remove data.',
  back: 'About the measurements',
  kind: 'Request',
  kinds: {
    opt_out: 'Stop measurements',
    abuse: 'Report abuse',
    data_removal: 'Remove collected data',
    other: 'Something else',
  },
  kindHints: {
    opt_out: 'No more measurements to an address, prefix, hostname, domain or AS.',
    abuse: 'The traffic caused harm or broke a limit.',
    data_removal: 'Delete results that were collected for a target.',
    other: 'Any other question about the measurements.',
  },
  subject: 'What is concerned',
  subjectHint: 'Address, prefix, hostname, domain or AS number. At most 300 characters.',
  contact: 'Contact',
  contactHint:
    'An email address or another way to reach you. Without it the operators cannot confirm.',
  message: 'Message',
  messageHint: 'Optional if you named what is concerned. At most 5000 characters.',
  needSubject: 'Name what is concerned or write a message.',
  submit: 'Send report',
  privacy:
    'The report is stored with contact, subject and message. Only the operators of this installation read it. It is deleted two years after it was closed.',
  rateLimited: 'Five reports per hour can be sent from one address. Try again later.',
  rateLimitedIn:
    'Five reports per hour can be sent from one address. Try again in {minutes} minutes.',
  doneTitle: 'Report received',
  doneText:
    'The operators of this installation see it in their list of reports. If you gave a contact, they can answer you there.',
  reference: 'Reference',
  demoDone: 'Demo mode. The report was not sent to anybody.',
  another: 'Send another report',
};
